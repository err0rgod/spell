// Package supabase indexes the Supabase CLI into a spellbook of command
// entries. Parsing is deterministic and offline: Index reads only the
// committed fixtures under fixtures/. Refresh recaptures the same fixtures
// from a locally installed Supabase CLI binary when invoked by spellgen.
package supabase

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"spell/internal/helpadapter"
	"spell/internal/helptext"
	"spell/internal/spellbook"
)

// Adapter indexes Supabase CLI help fixtures.
type Adapter struct{}

// New returns the supabase adapter. The returned value implements both
// spellbook.Adapter and spellbook.Refresher.
func New() spellbook.Adapter {
	return &Adapter{}
}

// ID implements spellbook.Adapter.
func (a *Adapter) ID() string {
	return "supabase"
}

// adapterVersion versions the parsing behavior of this adapter.
const adapterVersion = "1"

// Index implements spellbook.Adapter. It parses the committed fixtures into
// one entry per command node, including the root.
func (a *Adapter) Index(ctx context.Context, fixtureDir string) (spellbook.Result, error) {
	if err := ctx.Err(); err != nil {
		return spellbook.Result{}, err
	}
	meta, err := helpadapter.LoadMeta(fixtureDir, "supabase")
	if err != nil {
		return spellbook.Result{}, err
	}
	help, err := helpadapter.LoadHelp(fixtureDir)
	if err != nil {
		return spellbook.Result{}, err
	}

	// Collect the command descriptions shown in each parent listing so child
	// entries can prefer the concise summary their parent documents.
	listings := make(map[string]string)
	keys := make([]string, 0, len(help))
	for key := range help {
		if helpadapter.IsArtifactPath(key) {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		collectListings(key, help[key], listings)
	}

	tool := spellbook.ToolInfo{
		ID:             "supabase",
		Name:           meta.Name,
		Aliases:        meta.Aliases,
		Version:        meta.Version,
		SourceKind:     meta.SourceKind,
		SourceRef:      meta.SourceRef,
		AdapterVersion: adapterVersion,
	}
	if tool.Name == "" {
		tool.Name = "supabase"
	}
	if tool.SourceKind == "" {
		tool.SourceKind = "help"
	}

	entries := make([]spellbook.Entry, 0, len(keys))
	for _, key := range keys {
		entry, err := buildEntry(key, help[key], listings)
		if err != nil {
			return spellbook.Result{}, fmt.Errorf("parse %q: %w", key, err)
		}
		if err := entry.Validate(); err != nil {
			return spellbook.Result{}, fmt.Errorf("entry for %q: %w", key, err)
		}
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })

	// The tool summary mirrors the root entry so it stays grounded in the
	// captured help text.
	for _, entry := range entries {
		if len(entry.Path) == 0 {
			tool.Summary = entry.Summary
			break
		}
	}
	tool.EntryCount = len(entries)
	return spellbook.Result{Tool: tool, Entries: entries}, nil
}

// buildEntry parses one captured help text into a spellbook entry.
func buildEntry(key, text string, listings map[string]string) (spellbook.Entry, error) {
	clean := helpadapter.SanitizeHelp(text)
	p := parseHelp(clean)

	var path []string
	if key != "" {
		path = strings.Fields(key)
	}

	entry := spellbook.Entry{
		ID:       spellbook.NewID("supabase", path...),
		Tool:     "supabase",
		Path:     path,
		Usage:    p.usage,
		Args:     p.args(),
		Flags:    p.flags(),
		Examples: p.examples,
		Intent:   helpadapter.IntentFor(path, intentGroups),
	}

	if summary := listings[key]; summary != "" {
		entry.Summary = summary
	}
	if entry.Summary == "" {
		entry.Summary = helptext.FirstSentence(p.descriptionText())
	}
	if entry.Summary == "" {
		entry.Summary = helpadapter.HumanizePath(path, "Supabase CLI overview")
	}

	explanation := p.descriptionText()
	if p.targetText() != "" {
		if explanation != "" {
			explanation += " "
		}
		explanation += p.targetText()
	}
	explanation = helpadapter.TruncateText(explanation, 2000)
	if explanation == "" {
		explanation = entry.Summary
	}
	entry.Explanation = explanation

	if len(p.usage) > 0 {
		entry.Synopsis = p.usage[0]
	}
	entry.RiskHints = helpadapter.RiskHintsFor(path, destructiveVerbs)
	return entry, nil
}

// intentGroups maps CLI verb and noun families onto their alternate phrasings.
var intentGroups = [][]string{
	{"deploy", "publish", "release", "ship"},
	{"delete", "remove", "destroy", "rm", "purge"},
	{"list", "ls", "show", "get", "describe"},
	{"create", "new", "add"},
	{"update", "edit", "modify"},
	{"env", "environment", "variables", "secrets"},
	{"logs", "log"},
	{"domains", "dns"},
	{"functions", "function"},
	{"db", "database", "migration", "migrations"},
}

// destructiveVerbs mark commands whose verb deletes or resets resources. The
// runner consults these hints in addition to its own rules.
var destructiveVerbs = map[string]bool{
	"delete":    true,
	"remove":    true,
	"rm":        true,
	"destroy":   true,
	"purge":     true,
	"terminate": true,
	"drop":      true,
	"reset":     true,
}

// collapse joins lines with single spaces and normalizes internal whitespace.
func collapse(lines []string) string {
	return strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
} // truncateText limits s to max runes, appending an ellipsis when cut.
