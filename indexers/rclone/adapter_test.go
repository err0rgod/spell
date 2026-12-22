package rclone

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
	if len(res.Entries) < 50 {
		t.Fatalf("entry count = %d, want at least 50", len(res.Entries))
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

	// Root entry with the global flag reference.
	root := findEntry(t, res.Entries)
	if len(root.Path) != 0 {
		t.Errorf("root path = %v, want empty", root.Path)
	}
	if len(root.Flags) < 100 {
		t.Errorf("root flag count = %d, want the global flag reference", len(root.Flags))
	}
	for _, f := range root.Flags {
		if !f.Global {
			t.Errorf("root flag %s should be global", f.Name)
			break
		}
	}
	if f, ok := hasFlag(root, "dry-run"); !ok {
		t.Error("root entry has no dry-run flag")
	} else if f.Short != "n" {
		t.Errorf("root dry-run short = %q, want n", f.Short)
	}
	if _, ok := hasFlag(root, "fast-list"); !ok {
		t.Error("root entry has no fast-list flag")
	}
	if f, ok := hasFlag(root, "cache-dir"); ok && strings.Contains(f.Description, "C:") {
		t.Errorf("root cache-dir description still contains a machine path: %q", f.Description)
	}

	// Core transfer commands.
	copyEntry := findEntry(t, res.Entries, "copy")
	if !strings.Contains(copyEntry.Summary, "Copy") {
		t.Errorf("copy summary = %q", copyEntry.Summary)
	}
	if f, ok := hasFlag(copyEntry, "checksum"); !ok || f.Short != "c" {
		t.Error("copy checksum flag missing or short alias wrong")
	}
	if f, ok := hasFlag(copyEntry, "cutoff-mode"); !ok || f.Default != "HARD" {
		t.Error("copy cutoff-mode flag missing or default not extracted")
	}
	if len(copyEntry.Args) < 2 {
		t.Errorf("copy args = %+v, want source and destination arguments", copyEntry.Args)
	}
	if len(copyEntry.Examples) == 0 {
		t.Error("copy entry has no documented examples")
	}
	syncEntry := findEntry(t, res.Entries, "sync")
	if !strings.Contains(strings.ToLower(syncEntry.Summary), "sync") {
		t.Errorf("sync summary = %q", syncEntry.Summary)
	}

	// Risk hints for destructive verbs.
	for _, path := range [][]string{{"delete"}, {"purge"}, {"rmdir"}} {
		e := findEntry(t, res.Entries, path...)
		if len(e.RiskHints) == 0 {
			t.Errorf("%v entry should carry a destructive risk hint", path)
		}
	}
}

func TestID(t *testing.T) {
	if got := New().ID(); got != ToolID {
		t.Errorf("ID() = %q, want %q", got, ToolID)
	}
}
