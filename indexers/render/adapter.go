// Package render indexes the Render CLI (binary name render) from captured
// help text.
//
// Index is offline and deterministic: it reads fixtures/meta.json and
// fixtures/help.json produced by Refresh, which walks the help tree of a local
// binary. Captured help text is treated as data; blocks addressed to AI agents
// are removed with helptext.StripAgentBlocks before storage.
package render

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"spell/internal/helptext"
	"spell/internal/spellbook"
)

const (
	// toolID is the stable spellbook identifier and command prefix.
	toolID = "render"
	// toolName is the primary binary name.
	toolName = "render"
	// defaultSummary is used when fixtures carry no tool summary.
	defaultSummary = "Interact with resources on Render"
	// defaultVersion is the pinned source version of the committed fixtures.
	defaultVersion = "2.44.0"
	// maxExplanation caps the per-entry explanation length.
	maxExplanation = 2000
)

// metaArgNames are usage placeholder names that describe command grammar
// rather than a positional argument, so they never become Arg entries.
var metaArgNames = map[string]bool{
	"command": true, "commands": true, "subcommand": true, "subcommands": true,
	"options": true, "flags": true, "args": true,
}

// intentSynonyms maps a path word to deterministic alternate phrasings used
// for search recall.
var intentSynonyms = map[string][]string{
	"deploy":  {"publish", "release"},
	"delete":  {"remove", "destroy", "purge", "terminate"},
	"list":    {"show", "get", "describe"},
	"get":     {"show", "describe", "fetch"},
	"create":  {"new", "add"},
	"update":  {"edit", "modify"},
	"logs":    {"log", "tail"},
	"config":  {"configuration", "settings"},
	"secrets": {"secret", "credentials"},
	"dns":     {"zone", "domain"},
	"workers": {"functions", "scripts"},
	"search":  {"find", "query"},
}

// destructiveVerbs mark command paths whose verb removes or disables state.
var destructiveVerbs = map[string]bool{
	"delete": true, "remove": true, "purge": true, "destroy": true,
	"terminate": true, "disable": true, "revoke": true, "uninstall": true,
	"reset": true,
}

// meta mirrors fixtures/meta.json as written by Refresh. SubcommandAliases
// records the "(alias: x)" notes captured from SUBCOMMANDS listings.
type meta struct {
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	Summary           string            `json:"summary,omitempty"`
	Version           string            `json:"version,omitempty"`
	SourceKind        string            `json:"source_kind,omitempty"`
	SourceRef         string            `json:"source_ref,omitempty"`
	AdapterVersion    string            `json:"adapter_version,omitempty"`
	CommandCount      int               `json:"command_count,omitempty"`
	SubcommandAliases map[string]string `json:"subcommand_aliases,omitempty"`
}

// Adapter implements spellbook.Adapter and spellbook.Refresher for the
// Render CLI.
type Adapter struct{}

// New returns the render tool adapter.
func New() spellbook.Adapter { return &Adapter{} }

// ID returns the stable tool identifier.
func (a *Adapter) ID() string { return toolID }

// Index parses the committed fixtures and returns the tool result. It never
// executes the render binary and never touches the network.
func (a *Adapter) Index(ctx context.Context, fixtureDir string) (spellbook.Result, error) {
	if err := ctx.Err(); err != nil {
		return spellbook.Result{}, err
	}
	m, texts, err := loadFixtures(fixtureDir)
	if err != nil {
		return spellbook.Result{}, err
	}
	if len(texts) == 0 {
		return spellbook.Result{}, errors.New("render: fixtures/help.json contains no help text")
	}

	paths := make([]string, 0, len(texts))
	for p := range texts {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	parsed := make(map[string]*parsedHelp, len(paths))
	for _, p := range paths {
		parsed[p] = parseHelp(texts[p])
	}

	// Child summaries and aliases come from the parent listing when available
	// and are not just an echo of the command name.
	summaries := make(map[string]string, len(paths))
	aliases := make(map[string][]string, len(paths))
	for _, p := range paths {
		base := strings.Fields(p)
		for _, c := range parsed[p].Subcommands {
			child := strings.Join(append(base, c.Name), " ")
			if _, ok := texts[child]; !ok {
				continue
			}
			s := collapseSpaces(c.Summary)
			if s != "" && s != p && s != c.Name {
				summaries[child] = s
			}
			if len(c.Aliases) > 0 {
				aliases[child] = c.Aliases
			}
		}
	}

	root := parsed[""]
	rootFlagNames := map[string]bool{}
	if root != nil {
		for _, f := range root.Flags {
			rootFlagNames[f.Name] = true
		}
	}

	entries := make([]spellbook.Entry, 0, len(paths))
	for _, p := range paths {
		entries = append(entries, buildEntry(p, parsed[p], summaries, aliases, rootFlagNames, m, root))
	}
	return spellbook.Result{Tool: toolInfo(m, root), Entries: entries}, nil
}

// buildEntry converts one parsed help text into a spellbook entry.
func buildEntry(path string, p *parsedHelp, summaries map[string]string, aliases map[string][]string, rootFlagNames map[string]bool, m meta, root *parsedHelp) spellbook.Entry {
	tokens := strings.Fields(path)
	e := spellbook.Entry{
		ID:   spellbook.NewID(toolID, tokens...),
		Tool: toolID,
		Path: tokens,
	}

	e.Summary = summaries[path]
	if e.Summary == "" && p.Description != "" {
		e.Summary = helptext.FirstSentence(p.Description)
	}
	if e.Summary == "" && p.Details != "" {
		e.Summary = helptext.FirstSentence(p.Details)
	}
	if e.Summary == "" && path == "" && root != nil && root.Description != "" {
		e.Summary = helptext.FirstSentence(root.Description)
	}
	if e.Summary == "" && path == "" && m.Summary != "" {
		e.Summary = helptext.FirstSentence(m.Summary)
	}
	if e.Summary == "" {
		e.Summary = humanizedPath(path)
	}
	e.Summary = collapseSpaces(e.Summary)

	e.Explanation = truncateText(joinNonEmpty("\n\n", p.Description, p.Details, p.Notes), maxExplanation)
	if e.Explanation == "" {
		e.Explanation = e.Summary
	}

	synopsis := ""
	if len(p.Usage) > 0 {
		synopsis = p.Usage[0]
	}
	if synopsis == "" {
		synopsis = "render"
		if path != "" {
			synopsis += " " + path
		}
	}
	e.Synopsis = synopsis
	e.Usage = p.Usage
	if len(e.Usage) == 0 {
		e.Usage = []string{synopsis}
	}

	e.Args = argsFromUsage(p.Usage)
	e.Flags = buildFlags(p, path == "", rootFlagNames)
	e.Examples = p.Examples

	intentExtra := []string{}
	intentExtra = append(intentExtra, aliases[path]...)
	if path == "" {
		// Ground the root entry with the tool name so search can match the
		// tool itself.
		intentExtra = append(intentExtra, toolID)
	}
	e.Intent = intentFor(path, intentExtra...)
	if isDestructive(tokens) {
		e.RiskHints = []string{"destructive"}
	}
	e.SourceRef = sourceRef(path)
	e.Normalize()
	return e
}

// buildFlags merges the FLAGS and inherited flag sections into spellbook
// flags. Inherited section flags are always global; on non-root entries, flags
// that also appear in the root FLAGS section are inherited from the tool.
func buildFlags(p *parsedHelp, isRoot bool, rootFlagNames map[string]bool) []spellbook.Flag {
	var out []spellbook.Flag
	seen := map[string]bool{}
	add := func(flags []parsedFlag, global bool) {
		for _, f := range flags {
			if f.Name == "" || seen[f.Name] {
				continue
			}
			seen[f.Name] = true
			g := global || (!isRoot && rootFlagNames[f.Name])
			out = append(out, spellbook.Flag{
				Name:        f.Name,
				Short:       f.Short,
				Type:        f.Type,
				Description: f.Desc,
				Global:      g,
			})
		}
	}
	add(p.Flags, false)
	add(p.Inherited, true)
	return out
}

// argsFromUsage derives positional arguments from usage line placeholders such
// as [serviceID] or <serviceID|serviceName>. Grammar placeholders such as
// <subcommand> and the [flags] token never become arguments.
func argsFromUsage(usage []string) []spellbook.Arg {
	var args []spellbook.Arg
	seen := map[string]bool{}
	for _, line := range usage {
		for _, tok := range strings.Fields(line) {
			if strings.EqualFold(tok, "[flags]") {
				continue
			}
			m := usagePlaceholderRe.FindStringSubmatch(tok)
			if m == nil {
				continue
			}
			name, required := m[1], false
			if m[2] != "" {
				name, required = m[2], true
			}
			variadic := strings.HasSuffix(name, "..")
			name = strings.TrimSuffix(name, "..")
			if name == "" || metaArgNames[strings.ToLower(name)] || seen[name] {
				continue
			}
			seen[name] = true
			args = append(args, spellbook.Arg{Name: name, Required: required, Variadic: variadic})
		}
	}
	return args
}

// intentFor builds the intent keyword string from path words, their synonyms,
// and any extra keywords such as listing aliases.
func intentFor(path string, extra ...string) string {
	seen := map[string]bool{}
	var words []string
	add := func(w string) {
		w = strings.ToLower(strings.TrimSpace(w))
		if w == "" || seen[w] {
			return
		}
		seen[w] = true
		words = append(words, w)
	}
	for _, tok := range strings.Fields(path) {
		add(tok)
		for _, syn := range intentSynonyms[tok] {
			add(syn)
		}
	}
	for _, w := range extra {
		add(w)
	}
	return strings.Join(words, " ")
}

// isDestructive reports whether any path token is a destructive verb.
func isDestructive(tokens []string) bool {
	for _, t := range tokens {
		if destructiveVerbs[t] {
			return true
		}
	}
	return false
}

// humanizedPath is the last-resort summary for nodes whose source documents no
// description at all.
func humanizedPath(path string) string {
	if path == "" {
		return toolName + " command line"
	}
	return toolName + " " + path
}

// sourceRef points at the fixture object backing an entry.
func sourceRef(path string) string {
	if path == "" {
		return "fixtures/help.json"
	}
	return "fixtures/help.json#/" + strings.ReplaceAll(path, " ", "/")
}

// toolInfo assembles ToolInfo from meta.json with grounded fallbacks.
func toolInfo(m meta, root *parsedHelp) spellbook.ToolInfo {
	t := spellbook.ToolInfo{
		ID:             m.ID,
		Name:           m.Name,
		Summary:        m.Summary,
		Version:        m.Version,
		SourceKind:     m.SourceKind,
		SourceRef:      m.SourceRef,
		AdapterVersion: m.AdapterVersion,
	}
	if t.ID == "" {
		t.ID = toolID
	}
	if t.Name == "" {
		t.Name = toolName
	}
	if t.Summary == "" {
		if root != nil && root.Description != "" {
			t.Summary = helptext.FirstSentence(root.Description)
		}
		if t.Summary == "" {
			t.Summary = defaultSummary
		}
	}
	if t.Version == "" {
		t.Version = defaultVersion
	}
	if t.SourceKind == "" {
		t.SourceKind = "help"
	}
	if t.SourceRef == "" {
		t.SourceRef = "render --help captured from the local Render CLI v" + t.Version
	}
	if t.AdapterVersion == "" {
		t.AdapterVersion = spellbook.AdapterVersion
	}
	return t
}

// truncateText cuts s to at most max runes without splitting a rune.
func truncateText(s string, max int) string {
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return strings.TrimSpace(string(r[:max]))
}

// joinNonEmpty joins the non-empty parts with sep.
func joinNonEmpty(sep string, parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}

// loadFixtures reads meta.json and help.json from fixtureDir. A missing
// meta.json falls back to in-code defaults; help.json is required.
func loadFixtures(dir string) (meta, map[string]string, error) {
	var m meta
	raw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	switch {
	case err == nil:
		if e := json.Unmarshal(raw, &m); e != nil {
			return meta{}, nil, fmt.Errorf("render: fixtures/meta.json: %w", e)
		}
	case errors.Is(err, os.ErrNotExist):
		// Defaults from code are used instead.
	default:
		return meta{}, nil, fmt.Errorf("render: read fixtures/meta.json: %w", err)
	}
	hj, err := os.ReadFile(filepath.Join(dir, "help.json"))
	if err != nil {
		return meta{}, nil, fmt.Errorf("render: read fixtures/help.json: %w", err)
	}
	var texts map[string]string
	if e := json.Unmarshal(hj, &texts); e != nil {
		return meta{}, nil, fmt.Errorf("render: fixtures/help.json: %w", e)
	}
	return m, texts, nil
}
