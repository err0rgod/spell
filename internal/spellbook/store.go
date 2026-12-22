package spellbook

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ErrNotFound is returned when a tool, command, or related record does not
// exist in the spellbook.
var ErrNotFound = errors.New("spellbook: not found")

// Store is a read-only view over a generated spellbook SQLite database.
type Store struct {
	db   *sql.DB
	path string
}

// Stats summarizes the contents of a spellbook database.
type Stats struct {
	SchemaVersion    string `json:"schema_version"`
	GeneratorVersion string `json:"generator_version"`
	LogicalDigest    string `json:"logical_digest"`
	Tools            int    `json:"tools"`
	Commands         int    `json:"commands"`
	Flags            int    `json:"flags"`
	Args             int    `json:"args"`
	Examples         int    `json:"examples"`
}

// sqliteDSN builds a SQLite file URI. Read-only stores are opened immutable
// because generated databases never change in place.
func sqliteDSN(path string, readOnly bool) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve database path: %w", err)
	}
	p := filepath.ToSlash(abs)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	if readOnly {
		q := url.Values{}
		q.Set("mode", "ro")
		q.Set("immutable", "1")
		u.RawQuery = q.Encode()
	}
	return u.String(), nil
}

// Open opens an existing spellbook database read-only. Callers must close the
// returned store.
func Open(ctx context.Context, path string) (*Store, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("open spellbook %s: %w", path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("open spellbook %s: path is a directory", path)
	}
	dsn, err := sqliteDSN(path, true)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open spellbook %s: %w", path, err)
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("open spellbook %s: %w", path, err)
	}
	s := &Store{db: db, path: path}
	version, err := s.MetaValue(ctx, "schema_version")
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("spellbook %s is not a valid snapshot: %w", path, err)
	}
	if version != fmt.Sprint(SchemaVersion) {
		db.Close()
		return nil, fmt.Errorf("spellbook schema version %q is not supported by this binary (expected %d); regenerate the spellbook", version, SchemaVersion)
	}
	return s, nil
}

// NewStore wraps an existing database handle. It is used by tests that build
// databases in temporary files.
func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

// Close releases the underlying database handle.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// DB exposes the underlying handle for the search engine and tests.
func (s *Store) DB() *sql.DB {
	return s.db
}

// Path returns the filesystem path of the opened database, or an empty string
// for stores created with NewStore.
func (s *Store) Path() string {
	return s.path
}

// MetaValue returns a single meta table value.
func (s *Store) MetaValue(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("meta key %q: %w", key, ErrNotFound)
	}
	if err != nil {
		return "", err
	}
	return v, nil
}

// Stats returns counts and provenance metadata for the database.
func (s *Store) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	var err error
	if st.SchemaVersion, err = s.MetaValue(ctx, "schema_version"); err != nil {
		return st, err
	}
	if st.GeneratorVersion, err = s.MetaValue(ctx, "generator_version"); err != nil {
		return st, err
	}
	if st.LogicalDigest, err = s.MetaValue(ctx, "logical_digest"); err != nil {
		return st, err
	}
	counts := []struct {
		query string
		dst   *int
	}{
		{`SELECT COUNT(*) FROM tools`, &st.Tools},
		{`SELECT COUNT(*) FROM commands`, &st.Commands},
		{`SELECT COUNT(*) FROM params WHERE kind = 'flag'`, &st.Flags},
		{`SELECT COUNT(*) FROM params WHERE kind = 'arg'`, &st.Args},
		{`SELECT COUNT(*) FROM examples`, &st.Examples},
	}
	for _, c := range counts {
		if err := s.db.QueryRowContext(ctx, c.query).Scan(c.dst); err != nil {
			return st, fmt.Errorf("count stats: %w", err)
		}
	}
	return st, nil
}

func scanTool(scanner interface{ Scan(...any) error }) (ToolInfo, error) {
	var t ToolInfo
	var aliases string
	err := scanner.Scan(&t.ID, &t.Name, &aliases, &t.Summary, &t.Version, &t.SourceKind, &t.SourceRef, &t.FixtureSHA256, &t.AdapterVersion, &t.EntryCount)
	if err != nil {
		return t, err
	}
	if aliases != "" {
		for _, a := range strings.Split(aliases, ",") {
			if a = strings.TrimSpace(a); a != "" {
				t.Aliases = append(t.Aliases, a)
			}
		}
	}
	return t, nil
}

// Tools returns every indexed tool ordered by ID.
func (s *Store) Tools(ctx context.Context) ([]ToolInfo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, aliases, summary, version, source_kind, source_ref, fixture_sha256, adapter_version, entry_count FROM tools ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list tools: %w", err)
	}
	defer rows.Close()
	var tools []ToolInfo
	for rows.Next() {
		t, err := scanTool(rows)
		if err != nil {
			return nil, fmt.Errorf("scan tool: %w", err)
		}
		tools = append(tools, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list tools: %w", err)
	}
	return tools, nil
}

// Tool resolves a tool by ID, name, or alias, case-insensitively.
func (s *Store) Tool(ctx context.Context, idOrAlias string) (*ToolInfo, error) {
	key := strings.ToLower(strings.TrimSpace(idOrAlias))
	if key == "" {
		return nil, ErrNotFound
	}
	tools, err := s.Tools(ctx)
	if err != nil {
		return nil, err
	}
	for i := range tools {
		t := &tools[i]
		if strings.ToLower(t.ID) == key || strings.ToLower(t.Name) == key {
			return t, nil
		}
		for _, a := range t.Aliases {
			if strings.ToLower(a) == key {
				return t, nil
			}
		}
	}
	return nil, ErrNotFound
}

// loadEntries loads commands and their parameters for a tool or a single
// command. Full mode also loads examples and related IDs.
func (s *Store) loadEntries(ctx context.Context, where string, full bool, args ...any) ([]Entry, error) {
	query := `SELECT id, tool_id, path, summary, intent, explanation, synopsis, usage, risk_hints, source_ref FROM commands WHERE ` + where + ` ORDER BY tool_id, path, id`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("load commands: %w", err)
	}
	var entries []Entry
	index := make(map[string]int)
	for rows.Next() {
		var e Entry
		var path, usageJSON, riskJSON string
		if err := rows.Scan(&e.ID, &e.Tool, &path, &e.Summary, &e.Intent, &e.Explanation, &e.Synopsis, &usageJSON, &riskJSON, &e.SourceRef); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan command: %w", err)
		}
		if path != "" {
			e.Path = strings.Split(path, " ")
		}
		if err := json.Unmarshal([]byte(usageJSON), &e.Usage); err != nil {
			rows.Close()
			return nil, fmt.Errorf("decode usage for %s: %w", e.ID, err)
		}
		if err := json.Unmarshal([]byte(riskJSON), &e.RiskHints); err != nil {
			rows.Close()
			return nil, fmt.Errorf("decode risk hints for %s: %w", e.ID, err)
		}
		index[e.ID] = len(entries)
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("load commands: %w", err)
	}
	rows.Close()
	if len(entries) == 0 {
		return entries, nil
	}

	paramQuery := `SELECT p.command_id, p.kind, p.name, p.short, p.type, p.description, p.required, p.default_value, p.repeatable, p.is_global, p.single_dash, p.variadic FROM params p JOIN commands c ON c.id = p.command_id WHERE c.` + where + ` ORDER BY p.command_id, p.kind, p.ord`
	prows, err := s.db.QueryContext(ctx, paramQuery, args...)
	if err != nil {
		return nil, fmt.Errorf("load params: %w", err)
	}
	for prows.Next() {
		var cmdID, kind, name, short, typ, desc, def string
		var required, repeatable, global, singleDash, variadic int
		if err := prows.Scan(&cmdID, &kind, &name, &short, &typ, &desc, &required, &def, &repeatable, &global, &singleDash, &variadic); err != nil {
			prows.Close()
			return nil, fmt.Errorf("scan param: %w", err)
		}
		i, ok := index[cmdID]
		if !ok {
			continue
		}
		if kind == "flag" {
			entries[i].Flags = append(entries[i].Flags, Flag{
				Name: name, Short: short, Type: typ, Description: desc,
				Required: required != 0, Default: def, Repeatable: repeatable != 0,
				Global: global != 0, SingleDash: singleDash != 0,
			})
		} else {
			entries[i].Args = append(entries[i].Args, Arg{
				Name: name, Type: typ, Description: desc, Required: required != 0,
				Default: def, Variadic: variadic != 0,
			})
		}
	}
	if err := prows.Err(); err != nil {
		prows.Close()
		return nil, fmt.Errorf("load params: %w", err)
	}
	prows.Close()

	if !full {
		return entries, nil
	}

	exQuery := `SELECT e.command_id, e.command, e.description FROM examples e JOIN commands c ON c.id = e.command_id WHERE c.` + where + ` ORDER BY e.command_id, e.ord`
	erows, err := s.db.QueryContext(ctx, exQuery, args...)
	if err != nil {
		return nil, fmt.Errorf("load examples: %w", err)
	}
	for erows.Next() {
		var cmdID string
		var ex Example
		if err := erows.Scan(&cmdID, &ex.Command, &ex.Description); err != nil {
			erows.Close()
			return nil, fmt.Errorf("scan example: %w", err)
		}
		if i, ok := index[cmdID]; ok {
			entries[i].Examples = append(entries[i].Examples, ex)
		}
	}
	if err := erows.Err(); err != nil {
		erows.Close()
		return nil, fmt.Errorf("load examples: %w", err)
	}
	erows.Close()

	relQuery := `SELECT r.command_id, r.related_id FROM related r JOIN commands c ON c.id = r.command_id WHERE c.` + where + ` ORDER BY r.command_id, r.ord`
	rrows, err := s.db.QueryContext(ctx, relQuery, args...)
	if err != nil {
		return nil, fmt.Errorf("load related: %w", err)
	}
	for rrows.Next() {
		var cmdID, relID string
		if err := rrows.Scan(&cmdID, &relID); err != nil {
			rrows.Close()
			return nil, fmt.Errorf("scan related: %w", err)
		}
		if i, ok := index[cmdID]; ok {
			entries[i].Related = append(entries[i].Related, relID)
		}
	}
	if err := rrows.Err(); err != nil {
		rrows.Close()
		return nil, fmt.Errorf("load related: %w", err)
	}
	rrows.Close()
	return entries, nil
}

// EntriesByTool returns full entries for one tool ordered by path.
func (s *Store) EntriesByTool(ctx context.Context, toolID string) ([]Entry, error) {
	return s.loadEntries(ctx, "tool_id = ?", true, toolID)
}

// CompletionEntries returns entries for one tool with flags and args only. It
// skips examples and related records to keep interactive completion fast.
func (s *Store) CompletionEntries(ctx context.Context, toolID string) ([]Entry, error) {
	return s.loadEntries(ctx, "tool_id = ?", false, toolID)
}

// Entry returns one full entry by ID.
func (s *Store) Entry(ctx context.Context, id string) (*Entry, error) {
	entries, err := s.loadEntries(ctx, "id = ?", true, id)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("command %q: %w", id, ErrNotFound)
	}
	return &entries[0], nil
}

// EntryByPath resolves a command by tool ID and subcommand path.
func (s *Store) EntryByPath(ctx context.Context, toolID string, path []string) (*Entry, error) {
	entries, err := s.loadEntries(ctx, "tool_id = ? AND path = ?", true, toolID, strings.Join(path, " "))
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("command %q: %w", strings.Join(append([]string{toolID}, path...), " "), ErrNotFound)
	}
	return &entries[0], nil
}

// RelatedEntries loads the entries referenced by an entry's Related list,
// preserving order and skipping IDs that no longer exist.
func (s *Store) RelatedEntries(ctx context.Context, e Entry) ([]Entry, error) {
	out := make([]Entry, 0, len(e.Related))
	for _, id := range e.Related {
		rel, err := s.Entry(ctx, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, *rel)
	}
	return out, nil
}

// ToolEntriesByGroup returns entries of a tool whose path starts with the
// given group token. An empty group returns all entries. Results are ordered
// by path.
func (s *Store) ToolEntriesByGroup(ctx context.Context, toolID, group string) ([]Entry, error) {
	entries, err := s.EntriesByTool(ctx, toolID)
	if err != nil {
		return nil, err
	}
	if group == "" {
		return entries, nil
	}
	var out []Entry
	for _, e := range entries {
		if len(e.Path) > 0 && strings.EqualFold(e.Path[0], group) {
			out = append(out, e)
		}
	}
	return out, nil
}

// Groups summarizes the first path token of every entry for a tool.
type Group struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// ToolGroups returns first-level groups for a tool ordered by name. Entries
// with an empty path are counted under the empty group name.
func (s *Store) ToolGroups(ctx context.Context, toolID string) ([]Group, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT CASE WHEN instr(path, ' ') > 0 THEN substr(path, 1, instr(path, ' ') - 1) ELSE path END AS grp, COUNT(*) FROM commands WHERE tool_id = ? GROUP BY grp ORDER BY grp`, toolID)
	if err != nil {
		return nil, fmt.Errorf("list groups: %w", err)
	}
	defer rows.Close()
	var groups []Group
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.Name, &g.Count); err != nil {
			return nil, fmt.Errorf("scan group: %w", err)
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list groups: %w", err)
	}
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].Name < groups[j].Name })
	return groups, nil
}
