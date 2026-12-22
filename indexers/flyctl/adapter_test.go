package flyctl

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
	if len(res.Tool.Aliases) != 1 || res.Tool.Aliases[0] != "fly" {
		t.Errorf("tool aliases = %v, want [fly]", res.Tool.Aliases)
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
	if len(res.Entries) < 100 {
		t.Fatalf("entry count = %d, want at least 100", len(res.Entries))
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
		if strings.Contains(e.Summary, "Error accessing home directory") {
			t.Errorf("entry %s: summary still contains the capture warning banner", e.ID)
		}
	}

	// Root entry with normalized usage lines.
	root := findEntry(t, res.Entries)
	if len(root.Path) != 0 {
		t.Errorf("root path = %v, want empty", root.Path)
	}
	if len(root.Usage) < 2 || root.Usage[1] != "flyctl [command]" {
		t.Errorf("root usage = %q", root.Usage)
	}
	if _, ok := hasFlag(root, "access-token"); !ok {
		t.Error("root entry has no access-token flag")
	}

	// deploy entry with documented flags.
	deploy := findEntry(t, res.Entries, "deploy")
	if !strings.Contains(deploy.Summary, "Deploy") && !strings.Contains(deploy.Summary, "roll it out") {
		t.Errorf("deploy summary = %q", deploy.Summary)
	}
	if f, ok := hasFlag(deploy, "app"); !ok || f.Short != "a" {
		t.Error("deploy app flag missing or short alias wrong")
	}
	if f, ok := hasFlag(deploy, "strategy"); !ok || f.Type != "string" {
		t.Error("deploy strategy flag missing or wrong type")
	}
	if f, ok := hasFlag(deploy, "max-concurrent"); !ok || f.Default != "8" {
		t.Error("deploy max-concurrent flag missing or default not extracted")
	}
	if f, ok := hasFlag(deploy, "config"); !ok || f.Short != "c" {
		t.Error("deploy config flag missing or short alias wrong")
	}

	// Discovered second level subcommands.
	for _, path := range [][]string{
		{"apps", "create"},
		{"apps", "destroy"},
		{"machine", "run"},
		{"machine", "destroy"},
		{"secrets", "set"},
		{"secrets", "unset"},
		{"volumes", "create"},
		{"ssh", "console"},
	} {
		e := findEntry(t, res.Entries, path...)
		if e.Summary == "" {
			t.Errorf("entry %v has empty summary", path)
		}
	}

	// Risk hints and args.
	appsDestroy := findEntry(t, res.Entries, "apps", "destroy")
	if len(appsDestroy.RiskHints) == 0 {
		t.Error("apps destroy entry should carry a destructive risk hint")
	}
	secretsSet := findEntry(t, res.Entries, "secrets", "set")
	if len(secretsSet.Args) == 0 || !secretsSet.Args[0].Variadic {
		t.Errorf("secrets set args = %+v, want a variadic NAME=VALUE argument", secretsSet.Args)
	}

	// Log intent for the logs command.
	logs := findEntry(t, res.Entries, "logs")
	if !strings.Contains(logs.Intent, "logs") {
		t.Errorf("logs intent = %q", logs.Intent)
	}
}

func TestID(t *testing.T) {
	if got := New().ID(); got != ToolID {
		t.Errorf("ID() = %q, want %q", got, ToolID)
	}
}
