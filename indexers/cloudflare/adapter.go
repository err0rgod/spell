// Package cloudflare indexes the Cloudflare CLI (binary names cf and
// cloudflare) from captured help text.
//
// Index is offline and deterministic: it reads fixtures/meta.json and
// fixtures/help.json produced by Refresh, which walks the help tree of a
// local binary. Captured help text is treated as data; banner blocks aimed at
// AI agents are removed with helptext.StripAgentBlocks before storage.
package cloudflare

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
	toolID = "cloudflare"
	// toolName is the primary binary name.
	toolName = "cloudflare"
	// defaultSummary is used when fixtures carry no tool summary.
	defaultSummary = "The Cloudflare CLI - manage your Cloudflare resources"
	// defaultVersion is the pinned source version of the committed fixtures.
	defaultVersion = "1.0.0-rc.7"
	// maxExplanation caps the per-entry explanation length.
	maxExplanation = 2000
)

// toolAliases are alternate binary names for the same tool.
var toolAliases = []string{"cf"}

// metaArgNames are synopsis placeholder names that describe command grammar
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

// meta mirrors fixtures/meta.json as written by Refresh.
type meta struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Aliases        []string `json:"aliases,omitempty"`
	Summary        string   `json:"summary,omitempty"`
	Version        string   `json:"version,omitempty"`
	SourceKind     string   `json:"source_kind,omitempty"`
	SourceRef      string   `json:"source_ref,omitempty"`
	AdapterVersion string   `json:"adapter_version,omitempty"`
	CommandCount   int      `json:"command_count,omitempty"`
}

// Adapter implements spellbook.Adapter and spellbook.Refresher for the
// Cloudflare CLI.
type Adapter struct{}

// New returns the cloudflare tool adapter.
func New() spellbook.Adapter { return &Adapter{} }

// ID returns the stable tool identifier.
func (a *Adapter) ID() string { return toolID }

// Index parses the committed fixtures and returns the tool result. It never
// executes the cloudflare binary and never touches the network.
func (a *Adapter) Index(ctx context.Context, fixtureDir string) (spellbook.Result, error) {
	if err := ctx.Err(); err != nil {
		return spellbook.Result{}, err
	}
	m, texts, err := loadFixtures(fixtureDir)
	if err != nil {
		return spellbook.Result{}, err
	}
	if len(texts) == 0 {
		return spellbook.Result{}, errors.New("cloudflare: fixtures/help.json contains no help text")
	}

	paths := make([]string, 0, len(texts))
	for p := range texts {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	parsed := make(map[string]*parsedHelp, len(paths))
	for _, p := range paths {
		parsed[p] = parseHelp(texts[p], strings.Fields(p))
	}

	// Child summaries come from the parent listing when available and are not
	// just an echo of the command name.
	summaries := make(map[string]string, len(paths))
	for _, p := range paths {
		base := strings.Fields(p)
		for _, c := range parsed[p].Commands {
			child := strings.Join(append(base, c.Child), " ")
			if _, ok := texts[child]; !ok {
				continue
			}
			s := collapseSpaces(c.Summary)
			if s == "" || s == p || s == c.Child {
				continue
			}
			summaries[child] = s
		}
	}

	root := parsed[""]
	entries := make([]spellbook.Entry, 0, len(paths))
	for _, p := range paths {
		entries = append(entries, buildEntry(p, parsed[p], summaries, m, root))
	}
	return spellbook.Result{Tool: toolInfo(m, root), Entries: entries}, nil
}

// buildEntry converts one parsed help text into a spellbook entry.
func buildEntry(path string, p *parsedHelp, summaries map[string]string, m meta, root *parsedHelp) spellbook.Entry {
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

	e.Explanation = truncateText(joinNonEmpty("\n\n", p.Description, p.Notes), maxExplanation)
	if e.Explanation == "" {
		e.Explanation = e.Summary
	}

	synopsis := p.Synopsis
	if synopsis == "" {
		synopsis = "cf"
		if path != "" {
			synopsis += " " + path
		}
	}
	e.Synopsis = synopsis
	e.Usage = p.Usage
	if len(e.Usage) == 0 {
		e.Usage = []string{synopsis}
	}

	e.Args = buildArgs(p)
	e.Flags = buildFlags(p)
	e.Examples = p.Examples
	intentExtra := []string(nil)
	if path == "" {
		// Ground the root entry with the tool name and its aliases so search
		// can match the tool itself.
		intentExtra = append(intentExtra, toolID)
		intentExtra = append(intentExtra, toolAliases...)
	}
	e.Intent = intentFor(path, intentExtra...)
	if isDestructive(tokens) {
		e.RiskHints = []string{"destructive"}
	}
	e.SourceRef = sourceRef(path)
	e.Normalize()
	return e
}

// buildArgs converts parsed positionals, falling back to placeholders from the
// synopsis line when the source documents no Positionals section. Synopsis
// placeholders refine required and variadic markers on documented positionals.
func buildArgs(p *parsedHelp) []spellbook.Arg {
	syn := synopsisArgs(p.Synopsis)
	var args []spellbook.Arg
	for _, a := range p.Positionals {
		sa := spellbook.Arg{
			Name:        a.Name,
			Type:        a.Type,
			Description: a.Desc,
			Default:     a.Default,
			Required:    a.Required,
			Variadic:    a.Variadic,
		}
		if info, ok := syn[a.Name]; ok {
			sa.Required = info.required
			sa.Variadic = sa.Variadic || info.variadic
		}
		args = append(args, sa)
	}
	if len(args) == 0 {
		args = argsFromSynopsis(p.Synopsis)
	}
	return args
}

// synopsisArg carries the required and variadic flags of one synopsis
// placeholder.
type synopsisArg struct {
	required bool
	variadic bool
}

// synopsisArgs maps positional placeholder names from the synopsis line to
// their flags: <name> is required, [name] is optional, and a trailing ".."
// marks variadic arguments. Grammar placeholder names are kept here so
// documented positionals with the same name inherit the markers; the fallback
// derivation in argsFromSynopsis filters them.
func synopsisArgs(synopsis string) map[string]synopsisArg {
	out := map[string]synopsisArg{}
	fields := strings.Fields(synopsis)
	if len(fields) == 0 {
		return out
	}
	for _, tok := range placeholderTokens(fields[1:]) {
		name, variadic, required := placeholderName(tok)
		if name == "" {
			continue
		}
		out[name] = synopsisArg{required: required, variadic: variadic}
	}
	return out
}

// argsFromSynopsis derives positional arguments from synopsis placeholders.
// Grammar placeholders such as <command> or [options] never become arguments.
func argsFromSynopsis(synopsis string) []spellbook.Arg {
	fields := strings.Fields(synopsis)
	if len(fields) == 0 {
		return nil
	}
	var args []spellbook.Arg
	for _, tok := range placeholderTokens(fields[1:]) {
		name, variadic, required := parsePlaceholder(tok)
		if name == "" {
			continue
		}
		args = append(args, spellbook.Arg{Name: name, Required: required, Variadic: variadic})
	}
	return args
}

// placeholderTokens filters a token list down to bracket or angle placeholders
// such as [worker] or <query>.
func placeholderTokens(tokens []string) []string {
	var out []string
	for _, tok := range tokens {
		if placeholderRe.MatchString(tok) {
			out = append(out, tok)
		}
	}
	return out
}

// parsePlaceholder extracts the inner name of one placeholder token plus its
// variadic and required flags. Grammar placeholders such as <command> return
// an empty name so they never become arguments.
func parsePlaceholder(tok string) (name string, variadic bool, required bool) {
	name, variadic, required = placeholderName(tok)
	if name == "" || metaArgNames[strings.ToLower(name)] {
		return "", variadic, required
	}
	return name, variadic, required
}

// placeholderName extracts the inner name of one placeholder token plus its
// variadic and required flags without grammar filtering.
func placeholderName(tok string) (name string, variadic bool, required bool) {
	inner := strings.TrimSuffix(strings.TrimPrefix(tok, "["), "]")
	inner = strings.TrimSuffix(strings.TrimPrefix(inner, "<"), ">")
	variadic = strings.HasSuffix(inner, "..")
	inner = strings.TrimSuffix(inner, "..")
	required = strings.HasPrefix(tok, "<")
	if inner == "" {
		return "", variadic, required
	}
	return inner, variadic, required
}

// buildFlags merges the option and global flag sections into spellbook flags,
// marking globals and dropping accidental duplicate names.
func buildFlags(p *parsedHelp) []spellbook.Flag {
	var out []spellbook.Flag
	seen := map[string]bool{}
	groups := []struct {
		flags  []parsedFlag
		global bool
	}{{p.Options, false}, {p.Global, true}}
	for _, group := range groups {
		for _, f := range group.flags {
			if f.Name == "" || seen[f.Name] {
				continue
			}
			seen[f.Name] = true
			out = append(out, spellbook.Flag{
				Name:        f.Name,
				Short:       f.Short,
				Type:        f.Type,
				Description: f.Desc,
				Required:    f.Required,
				Default:     f.Default,
				Repeatable:  f.Repeatable,
				Global:      group.global,
			})
		}
	}
	return out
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
		Aliases:        m.Aliases,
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
	if len(t.Aliases) == 0 {
		t.Aliases = toolAliases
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
		t.SourceRef = "cf --help captured from the local cf " + t.Version + " install"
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
			return meta{}, nil, fmt.Errorf("cloudflare: fixtures/meta.json: %w", e)
		}
	case errors.Is(err, os.ErrNotExist):
		// Defaults from code are used instead.
	default:
		return meta{}, nil, fmt.Errorf("cloudflare: read fixtures/meta.json: %w", err)
	}
	hj, err := os.ReadFile(filepath.Join(dir, "help.json"))
	if err != nil {
		return meta{}, nil, fmt.Errorf("cloudflare: read fixtures/help.json: %w", err)
	}
	var texts map[string]string
	if e := json.Unmarshal(hj, &texts); e != nil {
		return meta{}, nil, fmt.Errorf("cloudflare: fixtures/help.json: %w", e)
	}
	return m, texts, nil
}
