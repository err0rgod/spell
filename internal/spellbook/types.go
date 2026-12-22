// Package spellbook defines the spellbook schema, validation, SQLite storage,
// and embedded runtime loading shared by every Spell front end.
package spellbook

import (
	"context"
	"fmt"
	"strings"
)

// SchemaVersion is the logical schema version stored in the generated
// database. It is bumped whenever the schema or generation semantics change.
const SchemaVersion = 1

// AdapterVersion is the version of the adapter contract. Adapters report their
// own version in ToolInfo.AdapterVersion; this constant versions the interface
// expectations documented in docs/adding-a-tool.md.
const AdapterVersion = "1"

// ToolInfo describes a CLI tool and the provenance of its indexed data.
type ToolInfo struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Aliases        []string `json:"aliases,omitempty"`
	Summary        string   `json:"summary,omitempty"`
	Version        string   `json:"version,omitempty"`
	SourceKind     string   `json:"source_kind,omitempty"`
	SourceRef      string   `json:"source_ref,omitempty"`
	FixtureSHA256  string   `json:"fixture_sha256,omitempty"`
	AdapterVersion string   `json:"adapter_version,omitempty"`
	EntryCount     int      `json:"entry_count,omitempty"`
}

// Flag describes a command-line option. Name never includes leading dashes.
// Short is the single-character alias without a dash. SingleDash marks tools
// such as terraform that spell long options with one dash.
type Flag struct {
	Name        string `json:"name"`
	Short       string `json:"short,omitempty"`
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Default     string `json:"default,omitempty"`
	Repeatable  bool   `json:"repeatable,omitempty"`
	Global      bool   `json:"global,omitempty"`
	SingleDash  bool   `json:"single_dash,omitempty"`
}

// Arg describes a positional argument. Variadic marks arguments that accept
// multiple values.
type Arg struct {
	Name        string `json:"name"`
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Default     string `json:"default,omitempty"`
	Variadic    bool   `json:"variadic,omitempty"`
}

// Example is a documented usage example for a command.
type Example struct {
	Command     string `json:"command"`
	Description string `json:"description,omitempty"`
}

// Entry is one command in the spellbook. Path holds the subcommand tokens
// without the tool binary name. A root command such as curl may have an empty
// path.
type Entry struct {
	ID          string    `json:"id"`
	Tool        string    `json:"tool"`
	Path        []string  `json:"path,omitempty"`
	Summary     string    `json:"summary"`
	Intent      string    `json:"intent,omitempty"`
	Explanation string    `json:"explanation,omitempty"`
	Synopsis    string    `json:"synopsis,omitempty"`
	Usage       []string  `json:"usage,omitempty"`
	Args        []Arg     `json:"args,omitempty"`
	Flags       []Flag    `json:"flags,omitempty"`
	Examples    []Example `json:"examples,omitempty"`
	Related     []string  `json:"related,omitempty"`
	RiskHints   []string  `json:"risk_hints,omitempty"`
	SourceRef   string    `json:"source_ref,omitempty"`
}

// Result is what an adapter returns for one tool.
type Result struct {
	Tool    ToolInfo
	Entries []Entry
}

// Adapter indexes one CLI tool from committed fixtures. Implementations must be
// deterministic and must not access the network.
type Adapter interface {
	// ID returns the stable tool identifier, for example "git".
	ID() string
	// Index parses fixtures in fixtureDir and returns the tool metadata and
	// command entries.
	Index(ctx context.Context, fixtureDir string) (Result, error)
}

// Refresher is implemented by adapters that can recapture their fixtures from
// local binaries or pinned upstream sources. Refresh is only called by
// spellgen --refresh and is never used at runtime.
type Refresher interface {
	Refresh(ctx context.Context, fixtureDir string, logf func(format string, args ...any)) error
}

// NewID builds a deterministic entry ID from a tool ID and command path.
func NewID(tool string, path ...string) string {
	parts := make([]string, 0, len(path)+1)
	parts = append(parts, tool)
	for _, p := range path {
		p = strings.ToLower(strings.TrimSpace(p))
		p = strings.ReplaceAll(p, " ", "-")
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ":")
}

// CommandLine returns the canonical command line for an entry, using toolName
// as the leading binary token.
func (e Entry) CommandLine(toolName string) string {
	if len(e.Path) == 0 {
		return toolName
	}
	return toolName + " " + strings.Join(e.Path, " ")
}

// PathString returns the space-joined command path used as the database key.
func (e Entry) PathString() string {
	return strings.Join(e.Path, " ")
}

// Validate checks that an entry is internally consistent. It is called for
// every generated entry and returns descriptive errors for adapter authors.
func (e Entry) Validate() error {
	if e.ID == "" {
		return fmt.Errorf("entry has empty id")
	}
	if e.Tool == "" {
		return fmt.Errorf("%s: empty tool", e.ID)
	}
	if strings.TrimSpace(e.Summary) == "" {
		return fmt.Errorf("%s: empty summary", e.ID)
	}
	seenFlags := make(map[string]struct{}, len(e.Flags))
	for i, f := range e.Flags {
		if f.Name == "" {
			return fmt.Errorf("%s: flag %d has empty name", e.ID, i)
		}
		if strings.HasPrefix(f.Name, "-") || strings.ContainsAny(f.Name, " \t\n") {
			return fmt.Errorf("%s: flag %q must not contain dashes or whitespace", e.ID, f.Name)
		}
		if f.Short != "" && (len([]rune(f.Short)) != 1 || strings.ContainsAny(f.Short, " \t\n-")) {
			return fmt.Errorf("%s: flag %q has invalid short alias %q", e.ID, f.Name, f.Short)
		}
		if _, dup := seenFlags[f.Name]; dup {
			return fmt.Errorf("%s: duplicate flag %q", e.ID, f.Name)
		}
		seenFlags[f.Name] = struct{}{}
	}
	for i, a := range e.Args {
		if strings.TrimSpace(a.Name) == "" {
			return fmt.Errorf("%s: arg %d has empty name", e.ID, i)
		}
	}
	return nil
}

// Normalize trims and collapses whitespace so generated data is stable.
func (e *Entry) Normalize() {
	e.Summary = strings.TrimSpace(e.Summary)
	e.Intent = strings.TrimSpace(e.Intent)
	e.Explanation = strings.TrimSpace(e.Explanation)
	e.Synopsis = strings.TrimSpace(e.Synopsis)
	for i := range e.Flags {
		e.Flags[i].Name = strings.TrimSpace(e.Flags[i].Name)
		e.Flags[i].Short = strings.TrimSpace(e.Flags[i].Short)
		e.Flags[i].Type = strings.TrimSpace(e.Flags[i].Type)
		e.Flags[i].Description = strings.TrimSpace(e.Flags[i].Description)
		e.Flags[i].Default = strings.TrimSpace(e.Flags[i].Default)
	}
	for i := range e.Args {
		e.Args[i].Name = strings.TrimSpace(e.Args[i].Name)
		e.Args[i].Type = strings.TrimSpace(e.Args[i].Type)
		e.Args[i].Description = strings.TrimSpace(e.Args[i].Description)
		e.Args[i].Default = strings.TrimSpace(e.Args[i].Default)
	}
	for i := range e.Usage {
		e.Usage[i] = strings.TrimSpace(e.Usage[i])
	}
}
