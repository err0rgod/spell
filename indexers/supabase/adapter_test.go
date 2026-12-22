package supabase

import (
	"context"
	"strings"
	"testing"

	"spell/internal/spellbook"
)

// indexFixtures indexes the committed fixtures once per test.
func indexFixtures(t *testing.T) spellbook.Result {
	t.Helper()
	res, err := New().Index(context.Background(), "fixtures")
	if err != nil {
		t.Fatalf("index fixtures: %v", err)
	}
	return res
}

// mustFind returns the entry with the given ID or fails the test.
func mustFind(t *testing.T, res spellbook.Result, id string) spellbook.Entry {
	t.Helper()
	for _, e := range res.Entries {
		if e.ID == id {
			return e
		}
	}
	t.Fatalf("entry %q not found", id)
	return spellbook.Entry{}
}

// mustFlag returns the named flag of an entry or fails the test.
func mustFlag(t *testing.T, e spellbook.Entry, name string) spellbook.Flag {
	t.Helper()
	for _, f := range e.Flags {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("entry %q has no flag %q", e.ID, name)
	return spellbook.Flag{}
}

func TestIndexProducesValidUniqueEntries(t *testing.T) {
	res := indexFixtures(t)
	if len(res.Entries) < 100 {
		t.Fatalf("expected a full command tree, got %d entries", len(res.Entries))
	}
	seen := make(map[string]bool, len(res.Entries))
	for _, e := range res.Entries {
		if err := e.Validate(); err != nil {
			t.Errorf("entry %q: validate: %v", e.ID, err)
			continue
		}
		if seen[e.ID] {
			t.Errorf("duplicate entry id %q", e.ID)
		}
		seen[e.ID] = true
		if e.Summary == "" {
			t.Errorf("entry %q has an empty summary", e.ID)
		}
		if e.Explanation == "" {
			t.Errorf("entry %q has an empty explanation", e.ID)
		}
	}
	if !seen["supabase"] {
		t.Fatalf("root entry \"supabase\" is missing")
	}
}

func TestToolMetadata(t *testing.T) {
	res := indexFixtures(t)
	tool := res.Tool
	if tool.ID != "supabase" {
		t.Errorf("tool id = %q, want supabase", tool.ID)
	}
	if tool.Name != "supabase" {
		t.Errorf("tool name = %q, want supabase", tool.Name)
	}
	if tool.Version != "3.7.0" {
		t.Errorf("tool version = %q, want 3.7.0", tool.Version)
	}
	if tool.SourceKind != "help" {
		t.Errorf("source kind = %q, want help", tool.SourceKind)
	}
	if tool.SourceRef == "" {
		t.Errorf("source reference is empty")
	}
	if tool.AdapterVersion == "" {
		t.Errorf("adapter version is empty")
	}
	if tool.Summary == "" {
		t.Errorf("tool summary is empty")
	}
}

func TestRootEntry(t *testing.T) {
	res := indexFixtures(t)
	root := mustFind(t, res, "supabase")
	if len(root.Path) != 0 {
		t.Errorf("root path = %v, want empty", root.Path)
	}
	if root.Summary != "Supabase CLI." {
		t.Errorf("root summary = %q, want \"Supabase CLI.\"", root.Summary)
	}
	if root.Usage == nil || root.Usage[0] != "supabase <subcommand> [flags]" {
		t.Errorf("root usage = %v, want the documented usage line", root.Usage)
	}
	global := mustFlag(t, root, "output-format")
	if !global.Global {
		t.Errorf("root flag output-format is not marked global")
	}
}

func TestStartCommand(t *testing.T) {
	res := indexFixtures(t)
	start := mustFind(t, res, "supabase:start")
	if got := mustFlag(t, start, "exclude"); got.Short != "x" || got.Type != "string" {
		t.Errorf("exclude flag = %+v, want short x and type string", got)
	}
	mustFlag(t, start, "ignore-health-check")
	if start.Synopsis != "supabase start [flags]" {
		t.Errorf("start synopsis = %q", start.Synopsis)
	}
}

func TestDBSubtree(t *testing.T) {
	res := indexFixtures(t)
	db := mustFind(t, res, "supabase:db")
	if db.Summary == "" || db.Usage == nil {
		t.Fatalf("db entry missing summary or usage")
	}
	push := mustFind(t, res, "supabase:db:push")
	mustFlag(t, push, "dry-run")
	reset := mustFind(t, res, "supabase:db:reset")
	for _, hint := range reset.RiskHints {
		if hint == "destructive" {
			return
		}
	}
	t.Errorf("db reset entry has no destructive risk hint: %v", reset.RiskHints)
}

func TestBackupsRestoreTimestampFlag(t *testing.T) {
	res := indexFixtures(t)
	restore := mustFind(t, res, "supabase:backups:restore")
	got := mustFlag(t, restore, "timestamp")
	if got.Short != "t" || got.Type != "integer" {
		t.Errorf("timestamp flag = %+v, want short t and type integer", got)
	}
	profile := mustFlag(t, restore, "profile")
	if !profile.Global {
		t.Errorf("profile flag is not marked global on a leaf entry")
	}
	if len(restore.Examples) == 0 {
		t.Errorf("restore entry has no examples")
	}
}

func TestIntentKeywords(t *testing.T) {
	res := indexFixtures(t)
	push := mustFind(t, res, "supabase:db:push")
	for _, keyword := range []string{"db", "database"} {
		if !containsWord(push.Intent, keyword) {
			t.Errorf("db push intent %q lacks %q", push.Intent, keyword)
		}
	}
	secret := mustFind(t, res, "supabase:secrets")
	for _, keyword := range []string{"secrets", "env"} {
		if !containsWord(secret.Intent, keyword) {
			t.Errorf("secrets intent %q lacks %q", secret.Intent, keyword)
		}
	}
}

// containsWord reports whether the space-separated keyword list contains the
// exact word.
func containsWord(list, word string) bool {
	for _, f := range strings.Fields(list) {
		if f == word {
			return true
		}
	}
	return false
}
