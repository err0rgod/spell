// Package apt implements the spellbook adapter for the apt package manager.
//
// Fixtures hold sanitized output from apt --help, apt-get --help, and
// apt-cache --help. apt prints its user-facing command list under the
// "Most used commands:" heading; the auxiliary helps add the package manager
// commands that apt also accepts. Index parses the committed fixtures offline
// and deterministically, producing a root entry plus one entry per command.
package apt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"spell/internal/helpadapter"
	"spell/internal/spellbook"
)

const (
	toolID         = "apt"
	toolName       = "apt"
	toolSummary    = "Command-line package manager for Debian-based systems"
	sourceKind     = "help"
	sourceRef      = "apt 2.8.4 (amd64) --help, apt-get --help, apt-cache --help on Ubuntu 24.04"
	adapterVersion = "1"
	maxExplanation = 500
	rootIntent     = "package manager packages software install update upgrade remove search repository sources"
)

// intentGroups supplies deterministic synonyms for apt command paths.
var intentGroups = [][]string{
	{"delete", "remove", "uninstall", "purge", "erase", "autoremove", "clean", "autoclean"},
	{"install", "add", "reinstall", "satisfy", "build-dep", "download", "source"},
	{"update", "upgrade", "refresh", "full-upgrade", "dist-upgrade", "distclean"},
	{"search", "find", "lookup", "query"},
	{"list", "show", "info", "display", "policy", "depends", "rdepends", "showsrc", "pkgnames"},
	{"edit", "config", "configure", "sources", "repository", "repositories"},
	{"package", "packages", "software", "dependency", "dependencies"},
}

// Adapter implements spellbook.Adapter for apt.
type Adapter struct{}

// New returns the apt spellbook adapter.
func New() spellbook.Adapter { return &Adapter{} }

// ID returns the stable tool identifier.
func (a *Adapter) ID() string { return toolID }

// commandInfo is one command name and summary parsed from an apt help listing.
type commandInfo struct {
	name    string
	summary string
}

// examplesFile mirrors the optional fixtures/examples.json file.
type examplesFile struct {
	Examples map[string][]spellbook.Example `json:"examples"`
}

// Index parses the committed fixtures and returns the apt spellbook result.
// It never executes apt and never accesses the network.
func (a *Adapter) Index(ctx context.Context, fixtureDir string) (spellbook.Result, error) {
	if err := ctx.Err(); err != nil {
		return spellbook.Result{}, err
	}
	meta, texts, err := helpadapter.LoadFixtures(fixtureDir, toolID, toolName, sourceKind, sourceRef, adapterVersion)
	if err != nil {
		return spellbook.Result{}, err
	}
	rootRaw, ok := texts[""]
	if !ok || strings.TrimSpace(rootRaw) == "" {
		return spellbook.Result{}, errors.New("apt: help.json is missing the root apt help text")
	}
	for key, text := range texts {
		texts[key] = helpadapter.SanitizeHelp(text)
	}
	examples, err := loadExamples(fixtureDir)
	if err != nil {
		return spellbook.Result{}, err
	}

	rootText := texts[""]
	synopsis, usage, explanation := parseRootHelp(rootText)
	summary := strings.TrimSpace(meta.Summary)
	if summary == "" {
		summary = toolSummary
	}
	if explanation == "" {
		explanation = summary
	}
	root := spellbook.Entry{
		ID:          spellbook.NewID(toolID),
		Tool:        toolID,
		Summary:     summary,
		Intent:      rootIntent,
		Explanation: explanation,
		Synopsis:    synopsis,
		Usage:       usage,
		SourceRef:   "fixture:apt",
	}
	root.Normalize()
	if err := root.Validate(); err != nil {
		return spellbook.Result{}, fmt.Errorf("apt root: %w", err)
	}

	commands := collectCommands(texts)
	entries := make([]spellbook.Entry, 0, len(commands)+1)
	entries = append(entries, root)
	for _, cmd := range commands {
		if err := ctx.Err(); err != nil {
			return spellbook.Result{}, err
		}
		e := spellbook.Entry{
			ID:          spellbook.NewID(toolID, cmd.name),
			Tool:        toolID,
			Path:        []string{cmd.name},
			Summary:     cmd.summary,
			Intent:      helpadapter.IntentFor([]string{cmd.name}, intentGroups),
			Explanation: cmd.summary,
			Examples:    examples[cmd.name],
			RiskHints:   riskHints(cmd.name),
			SourceRef:   "fixture:apt",
		}
		e.Normalize()
		if err := e.Validate(); err != nil {
			return spellbook.Result{}, fmt.Errorf("apt %s: %w", cmd.name, err)
		}
		entries = append(entries, e)
	}

	return spellbook.Result{Tool: meta.ToolInfo(), Entries: entries}, nil
}

// parseRootHelp extracts the synopsis, usage lines, and description paragraph
// from the root apt --help fixture.
func parseRootHelp(text string) (synopsis string, usage []string, explanation string) {
	var desc []string
	inDesc := false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "Usage:") {
			u := strings.TrimSpace(strings.TrimPrefix(line, "Usage:"))
			if u != "" {
				if synopsis == "" {
					synopsis = u
				}
				usage = appendUnique(usage, u)
			}
			inDesc = true
			continue
		}
		if strings.Contains(line, "Most used commands:") {
			break
		}
		if inDesc {
			desc = append(desc, line)
		}
	}
	explanation = strings.Join(desc, " ")
	if explanation != "" {
		explanation = helpadapter.TruncateText(explanation, maxExplanation)
	}
	return synopsis, usage, explanation
}

// collectCommands merges command listings from the apt root help and the
// auxiliary apt-get and apt-cache help fixtures. apt's own command list wins
// when a command appears in more than one fixture.
func collectCommands(texts map[string]string) []commandInfo {
	seen := make(map[string]bool)
	var commands []commandInfo
	add := func(list []commandInfo) {
		for _, cmd := range list {
			if seen[cmd.name] {
				continue
			}
			seen[cmd.name] = true
			commands = append(commands, cmd)
		}
	}
	add(parseCommandList(texts[""]))
	for _, key := range []string{"apt-get", "apt-cache"} {
		add(parseCommandList(texts[key]))
	}
	sort.Slice(commands, func(i, j int) bool { return commands[i].name < commands[j].name })
	return commands
}

// parseCommandList extracts the indented "name - description" entries under
// the "Most used commands:" heading of an apt-family help page.
func parseCommandList(text string) []commandInfo {
	var out []commandInfo
	inList := false
	for _, raw := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(raw)
		if !inList {
			if trimmed == "Most used commands:" {
				inList = true
			}
			continue
		}
		if trimmed == "" {
			continue
		}
		if !strings.HasPrefix(raw, " ") {
			break
		}
		idx := strings.Index(trimmed, " - ")
		if idx <= 0 {
			continue
		}
		name := strings.TrimSpace(trimmed[:idx])
		summary := strings.TrimSpace(trimmed[idx+3:])
		if !validCommandName(name) || summary == "" {
			continue
		}
		out = append(out, commandInfo{name: name, summary: summary})
	}
	return out
}

// validCommandName accepts the lowercase hyphenated command names apt
// documents in its help listings.
func validCommandName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
		case r == '-' && i > 0:
		default:
			return false
		}
	}
	return true
}

// riskHints marks apt commands that remove packages or configuration.
func riskHints(cmd string) []string {
	switch cmd {
	case "remove", "purge", "autoremove", "distclean":
		return []string{"destructive"}
	}
	return nil
}

// appendUnique appends value to values when it is not already present.
func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

// loadExamples reads optional fixtures/examples.json. Missing files are
// allowed so the adapter still indexes help-only fixture sets.
func loadExamples(fixtureDir string) (map[string][]spellbook.Example, error) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "examples.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read examples.json: %w", err)
	}
	var parsed examplesFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("parse examples.json: %w", err)
	}
	return parsed.Examples, nil
}
