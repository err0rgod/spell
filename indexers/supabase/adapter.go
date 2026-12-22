// Package supabase indexes the Supabase CLI into a spellbook of command
// entries. Parsing is deterministic and offline: Index reads only the
// committed fixtures under fixtures/. Refresh recaptures the same fixtures
// from a locally installed Supabase CLI binary when invoked by spellgen.
package supabase

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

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

// fixtureMeta mirrors fixtures/meta.json.
type fixtureMeta struct {
	Tool       string   `json:"tool"`
	Name       string   `json:"name"`
	Aliases    []string `json:"aliases"`
	Version    string   `json:"version"`
	SourceKind string   `json:"source_kind"`
	SourceRef  string   `json:"source_ref"`
}

// loadMeta reads and validates fixtures/meta.json.
func loadMeta(fixtureDir string) (fixtureMeta, error) {
	var meta fixtureMeta
	data, err := os.ReadFile(filepath.Join(fixtureDir, "meta.json"))
	if err != nil {
		return meta, fmt.Errorf("read meta.json: %w", err)
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return meta, fmt.Errorf("parse meta.json: %w", err)
	}
	if meta.Tool != "supabase" {
		return meta, fmt.Errorf("meta.json tool is %q, want %q", meta.Tool, "supabase")
	}
	if meta.Version == "" {
		return meta, fmt.Errorf("meta.json has empty version")
	}
	return meta, nil
}

// loadHelp reads fixtures/help.json as a map from space-joined command paths
// to captured help text. The root command uses the empty string key.
func loadHelp(fixtureDir string) (map[string]string, error) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "help.json"))
	if err != nil {
		return nil, fmt.Errorf("read help.json: %w", err)
	}
	var help map[string]string
	if err := json.Unmarshal(data, &help); err != nil {
		return nil, fmt.Errorf("parse help.json: %w", err)
	}
	if len(help) == 0 {
		return nil, fmt.Errorf("help.json contains no commands")
	}
	if _, ok := help[""]; !ok {
		return nil, fmt.Errorf("help.json is missing the root command entry")
	}
	return help, nil
}

// Index implements spellbook.Adapter. It parses the committed fixtures into
// one entry per command node, including the root.
func (a *Adapter) Index(ctx context.Context, fixtureDir string) (spellbook.Result, error) {
	if err := ctx.Err(); err != nil {
		return spellbook.Result{}, err
	}
	meta, err := loadMeta(fixtureDir)
	if err != nil {
		return spellbook.Result{}, err
	}
	help, err := loadHelp(fixtureDir)
	if err != nil {
		return spellbook.Result{}, err
	}

	// Collect the command descriptions shown in each parent listing so child
	// entries can prefer the concise summary their parent documents.
	listings := make(map[string]string)
	keys := make([]string, 0, len(help))
	for key := range help {
		if isArtifactPath(key) {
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

// isArtifactPath reports whether a captured path is an extraction artifact:
// heading echoes end with ':' and description lines misparsed as subcommand
// names produce capitalized tokens. Real Supabase commands are lowercase.
func isArtifactPath(key string) bool {
	if strings.HasSuffix(key, ":") {
		return true
	}
	for _, tok := range strings.Fields(key) {
		for _, r := range tok {
			if r >= 'A' && r <= 'Z' {
				return true
			}
			break
		}
	}
	return false
}

// escapedSymbols maps ASCII symbol runes that helptext.Sanitize strips to
// private-use placeholders that survive sanitization. CLI help relies on
// these runes for value syntax (KEY=VALUE), placeholders (<subcommand>),
// alternatives (bash|zsh), shell variables ($TOKEN), code spans, and
// approximations, so they must survive normalization.
var escapedSymbols = map[string]string{
	"<": "\uE100",
	">": "\uE101",
	"=": "\uE102",
	"|": "\uE103",
	"$": "\uE104",
	"+": "\uE105",
	"^": "\uE106",
	"`": "\uE107",
	"~": "\uE108",
}

// escapeSymbols swaps strippable ASCII symbols for private-use placeholders.
func escapeSymbols(s string) string {
	for from, to := range escapedSymbols {
		s = strings.ReplaceAll(s, from, to)
	}
	return s
}

// unescapeSymbols restores the original ASCII symbols.
func unescapeSymbols(s string) string {
	for _, to := range escapedSymbols {
		from := symbolForPlaceholder(to)
		s = strings.ReplaceAll(s, to, from)
	}
	return s
}

// symbolForPlaceholder inverts the escapedSymbols mapping.
func symbolForPlaceholder(placeholder string) string {
	for from, to := range escapedSymbols {
		if to == placeholder {
			return from
		}
	}
	return placeholder
}

// sanitizeHelp normalizes captured help text while preserving the ASCII
// symbols that CLI help syntax depends on.
func sanitizeHelp(text string) string {
	return unescapeSymbols(helptext.Sanitize(helptext.StripAgentBlocks(escapeSymbols(text))))
}

// buildEntry parses one captured help text into a spellbook entry.
func buildEntry(key, text string, listings map[string]string) (spellbook.Entry, error) {
	clean := sanitizeHelp(text)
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
		Intent:   intentFor(path),
	}

	if summary := listings[key]; summary != "" {
		entry.Summary = summary
	}
	if entry.Summary == "" {
		entry.Summary = helptext.FirstSentence(p.descriptionText())
	}
	if entry.Summary == "" {
		entry.Summary = humanizePath(path)
	}

	explanation := p.descriptionText()
	if p.targetText() != "" {
		if explanation != "" {
			explanation += " "
		}
		explanation += p.targetText()
	}
	explanation = truncateText(explanation, 2000)
	if explanation == "" {
		explanation = entry.Summary
	}
	entry.Explanation = explanation

	if len(p.usage) > 0 {
		entry.Synopsis = p.usage[0]
	}
	entry.RiskHints = riskHintsFor(path)
	return entry, nil
}

// humanizePath builds a readable fallback summary from the command path.
func humanizePath(path []string) string {
	if len(path) == 0 {
		return "Supabase CLI overview"
	}
	last := path[len(path)-1]
	words := strings.Split(last, "-")
	for i, w := range words {
		if w == "" {
			continue
		}
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// intentFor returns intent keywords for a command path: the path words
// themselves plus synonyms for common CLI verb families.
func intentFor(path []string) string {
	var words []string
	seen := make(map[string]bool)
	add := func(w string) {
		w = strings.ToLower(strings.TrimSpace(w))
		if w == "" || seen[w] {
			return
		}
		seen[w] = true
		words = append(words, w)
	}
	var base []string
	for _, tok := range path {
		for _, w := range strings.Split(strings.ToLower(tok), "-") {
			add(w)
			base = append(base, w)
		}
	}
	for _, w := range base {
		for _, group := range intentGroups {
			match := false
			for _, g := range group {
				if w == g {
					match = true
					break
				}
			}
			if match {
				for _, g := range group {
					add(g)
				}
			}
		}
	}
	return strings.Join(words, " ")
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

// riskHintsFor returns deterministic risk hints for a command path.
func riskHintsFor(path []string) []string {
	for _, tok := range path {
		for _, w := range strings.Split(strings.ToLower(tok), "-") {
			if destructiveVerbs[w] {
				return []string{"destructive"}
			}
		}
	}
	return nil
}

// collapse joins lines with single spaces and normalizes internal whitespace.
func collapse(lines []string) string {
	return strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
} // truncateText limits s to max runes, appending an ellipsis when cut.
func truncateText(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return strings.TrimSpace(string(runes[:max])) + "..."
}
