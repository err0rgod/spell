// Package vercel indexes the Vercel CLI into a spellbook of command entries.
// Parsing is deterministic and offline: Index reads only the committed
// fixtures under fixtures/. Refresh recaptures the same fixtures from a
// locally installed Vercel CLI when invoked by spellgen.
package vercel

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"spell/internal/helpadapter"
	"spell/internal/helptext"
	"spell/internal/spellbook"
)

// Adapter indexes Vercel CLI help fixtures.
type Adapter struct{}

// New returns the vercel adapter. The returned value implements both
// spellbook.Adapter and spellbook.Refresher.
func New() spellbook.Adapter {
	return &Adapter{}
}

// ID implements spellbook.Adapter.
func (a *Adapter) ID() string {
	return "vercel"
}

// adapterVersion versions the parsing behavior of this adapter.
const adapterVersion = "1"

// Index implements spellbook.Adapter. It parses the committed fixtures into
// one entry per command node, including the root.
func (a *Adapter) Index(ctx context.Context, fixtureDir string) (spellbook.Result, error) {
	if err := ctx.Err(); err != nil {
		return spellbook.Result{}, err
	}
	meta, err := helpadapter.LoadMeta(fixtureDir, "vercel")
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
		ID:             "vercel",
		Name:           meta.Name,
		Aliases:        meta.Aliases,
		Version:        meta.Version,
		SourceKind:     meta.SourceKind,
		SourceRef:      meta.SourceRef,
		AdapterVersion: adapterVersion,
	}
	if tool.Name == "" {
		tool.Name = "vercel"
	}
	if tool.SourceKind == "" {
		tool.SourceKind = "help"
	}

	// Root global options are inherited by every subcommand; parse them once.
	var globalFlags []spellbook.Flag
	if root, ok := help[""]; ok {
		p := parseHelp(helpadapter.SanitizeHelp(root))
		globalFlags = p.flags(true)
	}

	entries := make([]spellbook.Entry, 0, len(keys))
	for _, key := range keys {
		entry, err := buildEntry(key, help[key], listings, globalFlags)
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
func buildEntry(key, text string, listings map[string]string, globalFlags []spellbook.Flag) (spellbook.Entry, error) {
	clean := helpadapter.SanitizeHelp(text)
	p := parseHelp(clean)

	var path []string
	if key != "" {
		path = strings.Fields(key)
	}

	var flags []spellbook.Flag
	if key == "" {
		// The root entry documents the global options itself.
		flags = p.flags(true)
	} else {
		// Child entries inherit the root's global options unless they
		// define a flag with the same name.
		flags = p.flags(false)
		seen := make(map[string]bool, len(flags)+len(globalFlags))
		for _, f := range flags {
			seen[f.Name] = true
		}
		for _, g := range globalFlags {
			if !seen[g.Name] {
				seen[g.Name] = true
				flags = append(flags, g)
			}
		}
	}

	entry := spellbook.Entry{
		ID:       spellbook.NewID("vercel", path...),
		Tool:     "vercel",
		Path:     path,
		Usage:    p.usageLines(),
		Synopsis: p.usageText,
		Args:     p.args(),
		Flags:    flags,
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
		entry.Summary = helpadapter.HumanizePath(path, "Vercel CLI")
	}

	explanation := helpadapter.TruncateText(p.descriptionText(), 2000)
	if explanation == "" {
		explanation = entry.Summary
	}
	entry.Explanation = explanation
	entry.RiskHints = helpadapter.RiskHintsFor(path, destructiveVerbs)
	return entry, nil
}

// intentGroups maps CLI verb and noun families onto their alternate phrasings.
var intentGroups = [][]string{
	{"deploy", "publish", "release", "ship"},
	{"delete", "remove", "destroy", "rm", "purge"},
	{"list", "ls", "show", "get", "describe"},
	{"create", "new", "add"},
	{"update", "edit", "modify", "set"},
	{"env", "environment", "variables", "secrets"},
	{"logs", "log"},
	{"domains", "dns", "domain"},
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

// versionRe matches a dotted version number in binary output.
var versionRe = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?`)
