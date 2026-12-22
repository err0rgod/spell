package spellbook_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"spell/internal/spellbook"
	"spell/internal/testbook"
)

func TestBuildAndQuery(t *testing.T) {
	ctx := context.Background()
	store := testbook.BuildStore(t)

	tools, err := store.Tools(ctx)
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if len(tools) != 9 {
		t.Fatalf("expected 9 tools, got %d", len(tools))
	}

	tool, err := store.Tool(ctx, "aws")
	if err != nil {
		t.Fatalf("resolve aws alias/name: %v", err)
	}
	if tool.ID != "awscli" {
		t.Fatalf("expected awscli tool, got %s", tool.ID)
	}
	tool, err = store.Tool(ctx, "CF")
	if err != nil || tool.ID != "cloudflare" {
		t.Fatalf("resolve cf alias: %v %v", tool, err)
	}

	commit, err := store.Entry(ctx, "git:commit")
	if err != nil {
		t.Fatalf("Entry git:commit: %v", err)
	}
	if len(commit.Flags) != 4 {
		t.Fatalf("expected 4 commit flags, got %d", len(commit.Flags))
	}
	if commit.Flags[0].Name != "amend" || commit.Flags[0].Description == "" {
		t.Fatalf("unexpected amend flag: %+v", commit.Flags[0])
	}
	if len(commit.Examples) != 1 || commit.Examples[0].Command != "git commit --amend" {
		t.Fatalf("unexpected examples: %+v", commit.Examples)
	}
	if len(commit.Args) != 1 || !commit.Args[0].Variadic {
		t.Fatalf("unexpected args: %+v", commit.Args)
	}

	related, err := store.RelatedEntries(ctx, *commit)
	if err != nil {
		t.Fatalf("RelatedEntries: %v", err)
	}
	if len(related) != 2 || related[0].ID != "git:reset" {
		t.Fatalf("unexpected related entries: %+v", related)
	}

	reset, err := store.EntryByPath(ctx, "git", []string{"reset"})
	if err != nil || reset.ID != "git:reset" {
		t.Fatalf("EntryByPath reset: %v %v", reset, err)
	}
	root, err := store.EntryByPath(ctx, "curl", nil)
	if err != nil || root.ID != "curl" {
		t.Fatalf("EntryByPath curl root: %v %v", root, err)
	}
	if _, err := store.EntryByPath(ctx, "git", []string{"nope"}); !errors.Is(err, spellbook.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing path, got %v", err)
	}
	if _, err := store.Entry(ctx, "nope"); !errors.Is(err, spellbook.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing entry, got %v", err)
	}

	awsEntries, err := store.EntriesByTool(ctx, "awscli")
	if err != nil {
		t.Fatalf("EntriesByTool: %v", err)
	}
	if len(awsEntries) != 5 {
		t.Fatalf("expected 5 aws entries, got %d", len(awsEntries))
	}
	groups, err := store.ToolGroups(ctx, "awscli")
	if err != nil {
		t.Fatalf("ToolGroups: %v", err)
	}
	if len(groups) != 2 || groups[0].Name != "ec2" || groups[0].Count != 2 || groups[1].Name != "s3api" || groups[1].Count != 3 {
		t.Fatalf("unexpected groups: %+v", groups)
	}

	comp, err := store.CompletionEntries(ctx, "git")
	if err != nil {
		t.Fatalf("CompletionEntries: %v", err)
	}
	for _, e := range comp {
		if len(e.Examples) != 0 || len(e.Related) != 0 {
			t.Fatalf("completion entries should not load examples or related: %+v", e)
		}
		if e.ID == "git:commit" && len(e.Flags) != 4 {
			t.Fatalf("completion entry should keep flags: %+v", e.Flags)
		}
	}

	stats, err := store.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.Tools != 9 || stats.Commands == 0 || stats.Flags == 0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if stats.SchemaVersion != "1" || stats.LogicalDigest == "" {
		t.Fatalf("missing provenance in stats: %+v", stats)
	}
}

func TestDatabaseIsReadOnly(t *testing.T) {
	store := testbook.BuildStore(t)
	if _, err := store.DB().Exec(`CREATE TABLE should_fail (id INTEGER)`); err == nil {
		t.Fatalf("expected write to read-only spellbook to fail")
	}
}

func TestDeterministicBuild(t *testing.T) {
	ctx := context.Background()
	prepared, err := spellbook.PrepareResults(testbook.Results())
	if err != nil {
		t.Fatalf("PrepareResults: %v", err)
	}
	dir := t.TempDir()
	a := filepath.Join(dir, "a.db")
	b := filepath.Join(dir, "b.db")
	da, err := spellbook.BuildDB(ctx, a, prepared)
	if err != nil {
		t.Fatalf("BuildDB a: %v", err)
	}
	db, err := spellbook.BuildDB(ctx, b, prepared)
	if err != nil {
		t.Fatalf("BuildDB b: %v", err)
	}
	if da != db {
		t.Fatalf("digest mismatch: %s vs %s", da, db)
	}
	canon, err := spellbook.CanonicalDigest(prepared)
	if err != nil {
		t.Fatalf("CanonicalDigest: %v", err)
	}
	if canon != da {
		t.Fatalf("canonical digest %s differs from build digest %s", canon, da)
	}
}

func TestPrepareResultsValidation(t *testing.T) {
	base := func() []spellbook.Result {
		return []spellbook.Result{{
			Tool: spellbook.ToolInfo{ID: "demo", Name: "demo"},
			Entries: []spellbook.Entry{
				{ID: "demo:ok", Tool: "demo", Path: []string{"ok"}, Summary: "Works"},
			},
		}}
	}

	t.Run("duplicate entry id", func(t *testing.T) {
		r := base()
		r[0].Entries = append(r[0].Entries, spellbook.Entry{ID: "demo:ok", Tool: "demo", Path: []string{"ok2"}, Summary: "Dup"})
		if _, err := spellbook.PrepareResults(r); err == nil {
			t.Fatal("expected duplicate ID error")
		}
	})
	t.Run("empty summary", func(t *testing.T) {
		r := base()
		r[0].Entries[0].Summary = "  "
		if _, err := spellbook.PrepareResults(r); err == nil {
			t.Fatal("expected empty summary error")
		}
	})
	t.Run("invalid flag name", func(t *testing.T) {
		r := base()
		r[0].Entries[0].Flags = []spellbook.Flag{{Name: "--bad"}}
		if _, err := spellbook.PrepareResults(r); err == nil {
			t.Fatal("expected invalid flag error")
		}
	})
	t.Run("dangling related", func(t *testing.T) {
		r := base()
		r[0].Entries[0].Related = []string{"demo:missing"}
		if _, err := spellbook.PrepareResults(r); err == nil {
			t.Fatal("expected dangling related error")
		}
	})
	t.Run("duplicate tool", func(t *testing.T) {
		r := append(base(), base()...)
		if _, err := spellbook.PrepareResults(r); err == nil {
			t.Fatal("expected duplicate tool error")
		}
	})
	t.Run("derived fields", func(t *testing.T) {
		r := base()
		out, err := spellbook.PrepareResults(r)
		if err != nil {
			t.Fatalf("PrepareResults: %v", err)
		}
		if out[0].Entries[0].Explanation != "Works" {
			t.Fatalf("expected explanation fallback to summary, got %q", out[0].Entries[0].Explanation)
		}
		if out[0].Tool.EntryCount != 1 || out[0].Tool.AdapterVersion == "" {
			t.Fatalf("expected derived tool fields, got %+v", out[0].Tool)
		}
	})
}

func TestNewID(t *testing.T) {
	cases := []struct {
		tool string
		path []string
		want string
	}{
		{"git", []string{"commit"}, "git:commit"},
		{"awscli", []string{"s3api", "put-object"}, "awscli:s3api:put-object"},
		{"cloudflare", []string{"DNS", "Records", "List"}, "cloudflare:dns:records:list"},
		{"curl", nil, "curl"},
		{"demo", []string{"sub command"}, "demo:sub-command"},
	}
	for _, tc := range cases {
		if got := spellbook.NewID(tc.tool, tc.path...); got != tc.want {
			t.Errorf("NewID(%q, %v) = %q, want %q", tc.tool, tc.path, got, tc.want)
		}
	}
}
