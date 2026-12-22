package stripe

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
	if len(res.Entries) < 80 {
		t.Fatalf("entry count = %d, want at least 80", len(res.Entries))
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
		if strings.Contains(e.Summary, "Agent guidance") {
			t.Errorf("entry %s: summary still contains agent guidance text", e.ID)
		}
	}

	// Root entry with global flags.
	root := findEntry(t, res.Entries)
	if len(root.Path) != 0 {
		t.Errorf("root path = %v, want empty", root.Path)
	}
	if f, ok := hasFlag(root, "api-key"); !ok {
		t.Error("root entry has no api-key flag")
	} else if !f.Global {
		t.Error("root api-key flag should be global")
	}

	// listen entry with documented flags.
	listen := findEntry(t, res.Entries, "listen")
	if !strings.Contains(listen.Summary, "webhook") {
		t.Errorf("listen summary = %q", listen.Summary)
	}
	if f, ok := hasFlag(listen, "forward-to"); !ok || f.Short != "f" {
		t.Error("listen forward-to flag missing or short alias wrong")
	}
	if f, ok := hasFlag(listen, "events"); !ok || f.Type != "strings" {
		t.Error("listen events flag missing or wrong type")
	}
	if len(listen.Examples) == 0 {
		t.Error("listen entry has no documented examples")
	}

	// Resource commands captured from the command map.
	accounts := findEntry(t, res.Entries, "accounts")
	if accounts.Summary == "" {
		t.Error("accounts entry has empty summary")
	}

	// Resource operation with documented request parameters.
	customersCreate := findEntry(t, res.Entries, "customers", "create")
	if f, ok := hasFlag(customersCreate, "address.city"); !ok {
		t.Error("customers create entry has no address.city parameter")
	} else if f.Type != "string" {
		t.Errorf("address.city type = %q, want string", f.Type)
	}
	if _, ok := hasFlag(customersCreate, "email"); !ok {
		t.Error("customers create entry has no email parameter")
	}

	// Risk hints for the delete API command.
	del := findEntry(t, res.Entries, "delete")
	if len(del.RiskHints) == 0 {
		t.Error("delete entry should carry a destructive risk hint")
	}
}

func TestID(t *testing.T) {
	if got := New().ID(); got != ToolID {
		t.Errorf("ID() = %q, want %q", got, ToolID)
	}
}
