package terraform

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
	if len(res.Entries) < 20 {
		t.Fatalf("entry count = %d, want at least 20", len(res.Entries))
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

	// Root entry with global options.
	root := findEntry(t, res.Entries)
	if len(root.Path) != 0 {
		t.Errorf("root path = %v, want empty", root.Path)
	}
	if f, ok := hasFlag(root, "chdir"); !ok {
		t.Error("root entry has no chdir flag")
	} else if !f.SingleDash {
		t.Error("root chdir flag should be single dash")
	} else if !f.Global {
		t.Error("root chdir flag should be global")
	}

	// plan entry with single dash flags.
	plan := findEntry(t, res.Entries, "plan")
	if !strings.Contains(plan.Summary, "plan") {
		t.Errorf("plan summary = %q", plan.Summary)
	}
	if f, ok := hasFlag(plan, "var"); !ok {
		t.Error("plan entry has no var flag")
	} else if !f.SingleDash {
		t.Error("plan var flag should be single dash")
	} else if f.Type != "string" {
		t.Errorf("plan var flag type = %q, want string", f.Type)
	}
	if f, ok := hasFlag(plan, "destroy"); !ok || !f.SingleDash {
		t.Error("plan destroy flag missing or not single dash")
	}
	if f, ok := hasFlag(plan, "refresh"); !ok || f.Type != "bool" {
		t.Error("plan refresh flag missing or not bool")
	}

	// Discovered subcommands.
	for _, path := range [][]string{
		{"state"},
		{"state", "list"},
		{"state", "rm"},
		{"workspace"},
		{"workspace", "delete"},
		{"providers"},
		{"providers", "schema"},
		{"metadata", "functions"},
		{"version"},
	} {
		e := findEntry(t, res.Entries, path...)
		if e.Summary == "" || e.ID == "" {
			t.Errorf("entry %v incomplete", path)
		}
	}

	// Usage and args from documented usage lines.
	stateList := findEntry(t, res.Entries, "state", "list")
	if len(stateList.Usage) == 0 || !strings.Contains(stateList.Usage[0], "state list") {
		t.Errorf("state list usage = %v", stateList.Usage)
	}

	// Risk hints for destructive verbs.
	destroy := findEntry(t, res.Entries, "destroy")
	if len(destroy.RiskHints) == 0 {
		t.Error("destroy entry should carry a destructive risk hint")
	}
	stateRm := findEntry(t, res.Entries, "state", "rm")
	if len(stateRm.RiskHints) == 0 {
		t.Error("state rm entry should carry a destructive risk hint")
	}

	// Intent keywords from the path plus synonyms.
	stateShow := findEntry(t, res.Entries, "state", "show")
	if !strings.Contains(stateShow.Intent, "list") && !strings.Contains(stateShow.Intent, "show") {
		t.Errorf("state show intent = %q, want list/show synonyms", stateShow.Intent)
	}
}

func TestID(t *testing.T) {
	if got := New().ID(); got != ToolID {
		t.Errorf("ID() = %q, want %q", got, ToolID)
	}
}
