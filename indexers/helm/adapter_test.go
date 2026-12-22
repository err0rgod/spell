package helm

import (
	"context"
	"strings"
	"testing"

	"spell/internal/spellbook"
)

// findEntry returns the entry for a command path.
func findEntry(t *testing.T, entries []spellbook.Entry, path ...string) spellbook.Entry {
	t.Helper()
	for _, e := range entries {
		if strings.Join(e.Path, " ") == strings.Join(path, " ") {
			return e
		}
	}
	t.Fatalf("entry %q not found", strings.Join(path, " "))
	return spellbook.Entry{}
}

// hasFlag reports whether the entry documents the named flag.
func hasFlag(e spellbook.Entry, name string) (spellbook.Flag, bool) {
	for _, f := range e.Flags {
		if f.Name == name {
			return f, true
		}
	}
	return spellbook.Flag{}, false
}

func TestIndex(t *testing.T) {
	adapter := New()
	res, err := adapter.Index(context.Background(), "fixtures")
	if err != nil {
		t.Fatalf("Index: %v", err)
	}

	// Tool metadata.
	if res.Tool.ID != ToolID {
		t.Errorf("tool id = %q, want %q", res.Tool.ID, ToolID)
	}
	if res.Tool.Name != toolName {
		t.Errorf("tool name = %q, want %q", res.Tool.Name, toolName)
	}
	if res.Tool.Version == "" {
		t.Error("tool version is empty")
	}
	if res.Tool.SourceKind != "help" {
		t.Errorf("source kind = %q, want help", res.Tool.SourceKind)
	}
	if res.Tool.SourceRef == "" {
		t.Error("source ref is empty")
	}
	if res.Tool.Summary == "" {
		t.Error("tool summary is empty")
	}

	// Entry sanity.
	if len(res.Entries) < 40 {
		t.Fatalf("entry count = %d, want at least 40", len(res.Entries))
	}
	ids := make(map[string]bool, len(res.Entries))
	for _, e := range res.Entries {
		if err := e.Validate(); err != nil {
			t.Errorf("entry %s: validate: %v", e.ID, err)
		}
		if ids[e.ID] {
			t.Errorf("duplicate entry id %s", e.ID)
		}
		ids[e.ID] = true
		if e.Summary == "" {
			t.Errorf("entry %s: empty summary", e.ID)
		}
		if e.Explanation == "" {
			t.Errorf("entry %s: empty explanation", e.ID)
		}
	}

	// Root entry.
	root := findEntry(t, res.Entries)
	if len(root.Path) != 0 {
		t.Errorf("root path = %v, want empty", root.Path)
	}
	if !strings.Contains(strings.ToLower(root.Summary), "package manager") {
		t.Errorf("root summary = %q", root.Summary)
	}
	if _, ok := hasFlag(root, "namespace"); !ok {
		t.Error("root entry has no namespace flag")
	}

	// install entry with documented flags and examples.
	install := findEntry(t, res.Entries, "install")
	if !strings.Contains(install.Summary, "installs a chart") {
		t.Errorf("install summary = %q", install.Summary)
	}
	if f, ok := hasFlag(install, "namespace"); !ok {
		t.Error("install entry has no namespace flag")
	} else if !f.Global {
		t.Error("install namespace flag should be global")
	} else if f.Short != "n" {
		t.Errorf("install namespace short = %q, want n", f.Short)
	}
	if f, ok := hasFlag(install, "generate-name"); !ok || f.Short != "g" {
		t.Error("install generate-name flag missing or short alias wrong")
	}
	if f, ok := hasFlag(install, "values"); !ok || f.Type != "strings" {
		t.Error("install values flag missing or wrong type")
	}
	if f, ok := hasFlag(install, "wait"); !ok || f.Default != "hookOnly" {
		t.Error("install wait flag missing or default not extracted")
	}
	if len(install.Examples) == 0 {
		t.Error("install entry has no documented examples")
	}
	for _, ex := range install.Examples {
		if !strings.HasPrefix(ex.Command, "helm ") {
			t.Errorf("example %q does not start with the helm binary name", ex.Command)
		}
	}

	// Discovered second level subcommands.
	for _, path := range [][]string{
		{"completion", "bash"},
		{"dependency", "build"},
		{"get", "all"},
		{"plugin", "install"},
		{"registry", "login"},
		{"repo", "add"},
		{"search", "hub"},
		{"show", "values"},
	} {
		e := findEntry(t, res.Entries, path...)
		if e.Summary == "" {
			t.Errorf("entry %v has empty summary", path)
		}
	}

	// Risk hints for destructive verbs.
	uninstall := findEntry(t, res.Entries, "uninstall")
	if len(uninstall.RiskHints) == 0 {
		t.Error("uninstall entry should carry a destructive risk hint")
	}

	// Args from documented usage lines.
	repoAdd := findEntry(t, res.Entries, "repo", "add")
	if len(repoAdd.Args) < 2 {
		t.Errorf("repo add args = %+v, want NAME and URL", repoAdd.Args)
	}
}

func TestID(t *testing.T) {
	if got := New().ID(); got != ToolID {
		t.Errorf("ID() = %q, want %q", got, ToolID)
	}
}
