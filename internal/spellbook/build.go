package spellbook

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	_ "modernc.org/sqlite"

	"spell/internal/textutil"
)

// GeneratorVersion identifies the snapshot generator that produced a
// database. It is stored in the meta table for provenance.
const GeneratorVersion = "1.0.0"

const schemaSQL = `
CREATE TABLE meta (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE tools (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	aliases TEXT NOT NULL DEFAULT '',
	summary TEXT NOT NULL DEFAULT '',
	version TEXT NOT NULL DEFAULT '',
	source_kind TEXT NOT NULL DEFAULT '',
	source_ref TEXT NOT NULL DEFAULT '',
	fixture_sha256 TEXT NOT NULL DEFAULT '',
	adapter_version TEXT NOT NULL DEFAULT '',
	entry_count INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE commands (
	id TEXT PRIMARY KEY,
	tool_id TEXT NOT NULL REFERENCES tools(id),
	path TEXT NOT NULL,
	summary TEXT NOT NULL,
	intent TEXT NOT NULL DEFAULT '',
	explanation TEXT NOT NULL DEFAULT '',
	synopsis TEXT NOT NULL DEFAULT '',
	usage TEXT NOT NULL DEFAULT '[]',
	risk_hints TEXT NOT NULL DEFAULT '[]',
	source_ref TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_commands_tool_path ON commands(tool_id, path);
CREATE TABLE params (
	command_id TEXT NOT NULL REFERENCES commands(id),
	ord INTEGER NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('flag', 'arg')),
	name TEXT NOT NULL,
	short TEXT NOT NULL DEFAULT '',
	type TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	required INTEGER NOT NULL DEFAULT 0,
	default_value TEXT NOT NULL DEFAULT '',
	repeatable INTEGER NOT NULL DEFAULT 0,
	is_global INTEGER NOT NULL DEFAULT 0,
	single_dash INTEGER NOT NULL DEFAULT 0,
	variadic INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (command_id, kind, ord)
);
CREATE INDEX idx_params_name ON params(name);
CREATE TABLE examples (
	command_id TEXT NOT NULL REFERENCES commands(id),
	ord INTEGER NOT NULL,
	command TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (command_id, ord)
);
CREATE TABLE related (
	command_id TEXT NOT NULL REFERENCES commands(id),
	ord INTEGER NOT NULL,
	related_id TEXT NOT NULL,
	PRIMARY KEY (command_id, ord)
);
CREATE TABLE vocab (
	term TEXT PRIMARY KEY,
	df INTEGER NOT NULL
);
CREATE VIRTUAL TABLE commands_fts USING fts5(
	command_id UNINDEXED,
	tool,
	path,
	summary,
	flags,
	examples,
	explanation,
	tags,
	tokenize = 'unicode61 remove_diacritics 2'
);
`

// PrepareResults normalizes and validates adapter output, fills derived tool
// fields, and returns results sorted deterministically. It does not modify the
// caller's slices beyond copying entries.
func PrepareResults(results []Result) ([]Result, error) {
	out := make([]Result, 0, len(results))
	seenTools := make(map[string]struct{}, len(results))
	for _, res := range results {
		tool := res.Tool
		tool.ID = strings.TrimSpace(tool.ID)
		tool.Name = strings.TrimSpace(tool.Name)
		if tool.ID == "" || tool.Name == "" {
			return nil, fmt.Errorf("adapter returned tool with empty id or name (id=%q name=%q)", tool.ID, tool.Name)
		}
		if _, dup := seenTools[tool.ID]; dup {
			return nil, fmt.Errorf("duplicate tool id %q", tool.ID)
		}
		seenTools[tool.ID] = struct{}{}
		if tool.AdapterVersion == "" {
			tool.AdapterVersion = AdapterVersion
		}
		entries := make([]Entry, 0, len(res.Entries))
		for _, e := range res.Entries {
			e.Tool = tool.ID
			e.Normalize()
			if e.Explanation == "" {
				e.Explanation = e.Summary
			}
			entries = append(entries, e)
		}
		sort.SliceStable(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
		out = append(out, Result{Tool: tool, Entries: entries})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Tool.ID < out[j].Tool.ID })

	seenEntries := make(map[string]string)
	for i := range out {
		for j := range out[i].Entries {
			e := &out[i].Entries[j]
			if err := e.Validate(); err != nil {
				return nil, fmt.Errorf("tool %s: %w", out[i].Tool.ID, err)
			}
			if prev, dup := seenEntries[e.ID]; dup {
				return nil, fmt.Errorf("duplicate entry id %q (tools %s and %s)", e.ID, prev, out[i].Tool.ID)
			}
			seenEntries[e.ID] = out[i].Tool.ID
		}
	}
	for i := range out {
		for j := range out[i].Entries {
			e := &out[i].Entries[j]
			for _, rel := range e.Related {
				if rel == e.ID {
					return nil, fmt.Errorf("%s: related references itself", e.ID)
				}
				if _, ok := seenEntries[rel]; !ok {
					return nil, fmt.Errorf("%s: related entry %q does not exist", e.ID, rel)
				}
			}
		}
		out[i].Tool.EntryCount = len(out[i].Entries)
	}
	return out, nil
}

// CanonicalDigest returns a deterministic digest of prepared results. The
// digest covers all data that ends up in the database except generator
// metadata, so it can be used to verify that a committed snapshot matches the
// fixtures.
func CanonicalDigest(results []Result) (string, error) {
	prepared, err := PrepareResults(results)
	if err != nil {
		return "", err
	}
	payload := struct {
		Schema    int      `json:"schema"`
		Generator string   `json:"generator"`
		Results   []Result `json:"results"`
	}{Schema: SchemaVersion, Generator: GeneratorVersion, Results: prepared}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal canonical spellbook: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// ftsText holds the indexed text for one entry.
type ftsText struct {
	tool        string
	path        string
	summary     string
	flags       string
	examples    string
	explanation string
	tags        string
}

func buildFTSText(tool ToolInfo, e Entry) ftsText {
	var flagParts []string
	for _, f := range e.Flags {
		flagParts = append(flagParts, "--"+f.Name)
		if f.Short != "" {
			flagParts = append(flagParts, "-"+f.Short)
		}
		if f.Description != "" {
			flagParts = append(flagParts, f.Description)
		}
	}
	for _, a := range e.Args {
		flagParts = append(flagParts, a.Name)
		if a.Description != "" {
			flagParts = append(flagParts, a.Description)
		}
	}
	var exParts []string
	for _, ex := range e.Examples {
		exParts = append(exParts, ex.Command, ex.Description)
	}
	toolField := strings.Join([]string{tool.ID, tool.Name, strings.Join(tool.Aliases, " ")}, " ")
	return ftsText{
		tool:        toolField,
		path:        strings.Join(e.Path, " "),
		summary:     e.Summary,
		flags:       strings.Join(flagParts, " "),
		examples:    strings.Join(exParts, " "),
		explanation: e.Explanation,
		tags:        e.Intent,
	}
}

func (t ftsText) all() string {
	return strings.Join([]string{t.tool, t.path, t.summary, t.flags, t.examples, t.explanation, t.tags}, "\n")
}

// BuildDB writes a fresh spellbook database to path and returns its logical
// digest. An existing file at path is replaced only after the new database is
// complete.
func BuildDB(ctx context.Context, path string, results []Result) (string, error) {
	prepared, err := PrepareResults(results)
	if err != nil {
		return "", err
	}
	digest, err := CanonicalDigest(prepared)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("create output directory: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".spellbook-*.db")
	if err != nil {
		return "", fmt.Errorf("create temp database: %w", err)
	}
	tmpPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return "", err
	}
	defer os.Remove(tmpPath)

	db, err := sql.Open("sqlite", tmpPath)
	if err != nil {
		return "", fmt.Errorf("open temp database: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "PRAGMA journal_mode=OFF; PRAGMA synchronous=OFF; PRAGMA page_size=4096;"); err != nil {
		db.Close()
		return "", fmt.Errorf("configure database: %w", err)
	}
	if _, err := db.ExecContext(ctx, schemaSQL); err != nil {
		db.Close()
		return "", fmt.Errorf("create schema: %w", err)
	}
	if err := insertAll(ctx, db, prepared, digest); err != nil {
		db.Close()
		return "", err
	}
	if _, err := db.ExecContext(ctx, "PRAGMA optimize; VACUUM;"); err != nil {
		db.Close()
		return "", fmt.Errorf("finalize database: %w", err)
	}
	if err := db.Close(); err != nil {
		return "", fmt.Errorf("close database: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		// Windows cannot rename over an existing file.
		if removeErr := os.Remove(path); removeErr == nil || errors.Is(removeErr, os.ErrNotExist) {
			if renameErr := os.Rename(tmpPath, path); renameErr == nil {
				return digest, nil
			}
		}
		return "", fmt.Errorf("install database: %w", err)
	}
	return digest, nil
}

func insertAll(ctx context.Context, db *sql.DB, results []Result, digest string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback()

	meta := map[string]string{
		"schema_version":    fmt.Sprint(SchemaVersion),
		"generator_version": GeneratorVersion,
		"logical_digest":    digest,
		"adapter_version":   AdapterVersion,
	}
	for k, v := range meta {
		if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES(?, ?)`, k, v); err != nil {
			return fmt.Errorf("insert meta %s: %w", k, err)
		}
	}

	toolStmt, err := tx.PrepareContext(ctx, `INSERT INTO tools(id, name, aliases, summary, version, source_kind, source_ref, fixture_sha256, adapter_version, entry_count) VALUES(?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer toolStmt.Close()
	cmdStmt, err := tx.PrepareContext(ctx, `INSERT INTO commands(id, tool_id, path, summary, intent, explanation, synopsis, usage, risk_hints, source_ref) VALUES(?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer cmdStmt.Close()
	paramStmt, err := tx.PrepareContext(ctx, `INSERT INTO params(command_id, ord, kind, name, short, type, description, required, default_value, repeatable, is_global, single_dash, variadic) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer paramStmt.Close()
	exStmt, err := tx.PrepareContext(ctx, `INSERT INTO examples(command_id, ord, command, description) VALUES(?,?,?,?)`)
	if err != nil {
		return err
	}
	defer exStmt.Close()
	relStmt, err := tx.PrepareContext(ctx, `INSERT INTO related(command_id, ord, related_id) VALUES(?,?,?)`)
	if err != nil {
		return err
	}
	defer relStmt.Close()
	ftsStmt, err := tx.PrepareContext(ctx, `INSERT INTO commands_fts(command_id, tool, path, summary, flags, examples, explanation, tags) VALUES(?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer ftsStmt.Close()

	df := make(map[string]int)
	boolInt := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	for _, res := range results {
		t := res.Tool
		if _, err := toolStmt.ExecContext(ctx, t.ID, t.Name, strings.Join(t.Aliases, ","), t.Summary, t.Version, t.SourceKind, t.SourceRef, t.FixtureSHA256, t.AdapterVersion, t.EntryCount); err != nil {
			return fmt.Errorf("insert tool %s: %w", t.ID, err)
		}
		for _, e := range res.Entries {
			usageJSON, err := json.Marshal(nonNil(e.Usage))
			if err != nil {
				return err
			}
			riskJSON, err := json.Marshal(nonNil(e.RiskHints))
			if err != nil {
				return err
			}
			if _, err := cmdStmt.ExecContext(ctx, e.ID, t.ID, e.PathString(), e.Summary, e.Intent, e.Explanation, e.Synopsis, string(usageJSON), string(riskJSON), e.SourceRef); err != nil {
				return fmt.Errorf("insert command %s: %w", e.ID, err)
			}
			for i, f := range e.Flags {
				if _, err := paramStmt.ExecContext(ctx, e.ID, i, "flag", f.Name, f.Short, f.Type, f.Description, boolInt(f.Required), f.Default, boolInt(f.Repeatable), boolInt(f.Global), boolInt(f.SingleDash), 0); err != nil {
					return fmt.Errorf("insert flag %s of %s: %w", f.Name, e.ID, err)
				}
			}
			for i, a := range e.Args {
				if _, err := paramStmt.ExecContext(ctx, e.ID, i, "arg", a.Name, "", a.Type, a.Description, boolInt(a.Required), a.Default, 0, 0, 0, boolInt(a.Variadic)); err != nil {
					return fmt.Errorf("insert arg %s of %s: %w", a.Name, e.ID, err)
				}
			}
			for i, ex := range e.Examples {
				if _, err := exStmt.ExecContext(ctx, e.ID, i, ex.Command, ex.Description); err != nil {
					return fmt.Errorf("insert example of %s: %w", e.ID, err)
				}
			}
			for i, rel := range e.Related {
				if _, err := relStmt.ExecContext(ctx, e.ID, i, rel); err != nil {
					return fmt.Errorf("insert related of %s: %w", e.ID, err)
				}
			}
			ft := buildFTSText(t, e)
			if _, err := ftsStmt.ExecContext(ctx, e.ID, ft.tool, ft.path, ft.summary, ft.flags, ft.examples, ft.explanation, ft.tags); err != nil {
				return fmt.Errorf("insert search row %s: %w", e.ID, err)
			}
			seen := make(map[string]struct{})
			for _, tok := range textutil.Tokenize(ft.all()) {
				if _, ok := seen[tok]; ok {
					continue
				}
				seen[tok] = struct{}{}
				df[tok]++
			}
		}
	}

	vocabStmt, err := tx.PrepareContext(ctx, `INSERT INTO vocab(term, df) VALUES(?, ?)`)
	if err != nil {
		return err
	}
	defer vocabStmt.Close()
	terms := make([]string, 0, len(df))
	for term := range df {
		terms = append(terms, term)
	}
	sort.Strings(terms)
	for _, term := range terms {
		if _, err := vocabStmt.ExecContext(ctx, term, df[term]); err != nil {
			return fmt.Errorf("insert vocab %s: %w", term, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO commands_fts(commands_fts) VALUES('optimize')`); err != nil {
		return fmt.Errorf("optimize full text index: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit database: %w", err)
	}
	return nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
