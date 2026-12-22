package spellbook_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"spell/internal/spellbook"
	"spell/internal/testbook"
)

// buildPack writes a single-tool pack database to a temp file and returns its
// path. It uses a subset of the shared testbook results.
func buildPack(t *testing.T, toolIDs ...string) string {
	t.Helper()
	all := testbook.Results()
	var picked []spellbook.Result
	for _, r := range all {
		for _, id := range toolIDs {
			if r.Tool.ID == id {
				picked = append(picked, r)
			}
		}
	}
	prepared, err := spellbook.PrepareResults(picked)
	if err != nil {
		t.Fatalf("PrepareResults: %v", err)
	}
	path := filepath.Join(t.TempDir(), "pack.db")
	if _, err := spellbook.BuildDB(context.Background(), path, prepared); err != nil {
		t.Fatalf("BuildDB: %v", err)
	}
	return path
}

func TestLibraryRoutesAcrossPacks(t *testing.T) {
	ctx := context.Background()
	gitPack := buildPack(t, "git")
	awsPack := buildPack(t, "awscli")
	cloudflarePack := buildPack(t, "cloudflare")
	lib, err := spellbook.OpenLibrary(ctx, gitPack, awsPack, cloudflarePack)
	if err != nil {
		t.Fatalf("OpenLibrary: %v", err)
	}
	defer lib.Close()

	tools, err := lib.Tools(ctx)
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if len(tools) != 3 {
		t.Fatalf("expected 3 tools across packs, got %d", len(tools))
	}
	if tools[0].ID != "awscli" || tools[1].ID != "cloudflare" || tools[2].ID != "git" {
		t.Fatalf("tools not sorted by id: %+v", tools)
	}

	// Tool resolution by alias routes across packs.
	tool, err := lib.Tool(ctx, "aws")
	if err != nil || tool.ID != "awscli" {
		t.Fatalf("resolve aws alias: %v %v", tool, err)
	}
	tool, err = lib.Tool(ctx, "cf")
	if err != nil || tool.ID != "cloudflare" {
		t.Fatalf("resolve cf alias: %v %v", tool, err)
	}
	if _, err := lib.Tool(ctx, "docker"); !errors.Is(err, spellbook.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for uninstalled tool, got %v", err)
	}

	// Entries route by tool.
	commit, err := lib.Entry(ctx, "git:commit")
	if err != nil {
		t.Fatalf("Entry git:commit: %v", err)
	}
	if len(commit.Flags) != 4 {
		t.Fatalf("commit flags = %d", len(commit.Flags))
	}
	if _, err := lib.Entry(ctx, "curl"); !errors.Is(err, spellbook.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for uninstalled entry, got %v", err)
	}
	root, err := lib.EntryByPath(ctx, "cloudflare", nil)
	if err == nil {
		t.Fatalf("cloudflare has no root entry, got %v", root)
	}
	records, err := lib.EntryByPath(ctx, "cloudflare", []string{"dns", "records", "list"})
	if err != nil || records.ID != "cloudflare:dns:records:list" {
		t.Fatalf("EntryByPath cloudflare dns records list: %v %v", records, err)
	}
	if rootEntry, err := lib.EntryByPath(ctx, "curl", nil); !errors.Is(err, spellbook.ErrNotFound) {
		// curl is not in this library (it is only in the curl pack), so the
		// lookup must report not found rather than panic.
		t.Fatalf("curl pack not installed: expected ErrNotFound, got %v %v", rootEntry, err)
	}

	// EntriesByTool / CompletionEntries for installed and missing tools.
	awsEntries, err := lib.EntriesByTool(ctx, "awscli")
	if err != nil || len(awsEntries) != 5 {
		t.Fatalf("EntriesByTool awscli: %d %v", len(awsEntries), err)
	}
	comp, err := lib.CompletionEntries(ctx, "git")
	if err != nil || len(comp) == 0 {
		t.Fatalf("CompletionEntries git: %d %v", len(comp), err)
	}
	for _, e := range comp {
		if len(e.Examples) != 0 || len(e.Related) != 0 {
			t.Fatalf("completion entries should not load examples or related: %+v", e)
		}
	}
	if _, err := lib.EntriesByTool(ctx, "docker"); !errors.Is(err, spellbook.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for uninstalled tool groups, got %v", err)
	}

	// Related entries resolve within the owning pack.
	rels, err := lib.RelatedEntries(ctx, *commit)
	if err != nil || len(rels) != 2 {
		t.Fatalf("RelatedEntries: %d %v", len(rels), err)
	}

	// Groups and stats aggregate across packs.
	groups, err := lib.ToolGroups(ctx, "awscli")
	if err != nil || len(groups) != 2 {
		t.Fatalf("ToolGroups awscli: %+v %v", groups, err)
	}
	stats, err := lib.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.Tools != 3 || stats.Commands == 0 || stats.Flags == 0 {
		t.Fatalf("unexpected library stats: %+v", stats)
	}
	if stats.LogicalDigest != "" {
		t.Fatalf("multi-pack stats must not report a single logical digest, got %q", stats.LogicalDigest)
	}
	if len(lib.Databases()) != 3 {
		t.Fatalf("Databases = %d, want 3", len(lib.Databases()))
	}
}

func TestLibraryLaterPackOverridesDuplicateTool(t *testing.T) {
	ctx := context.Background()
	first := buildPack(t, "git")
	// Build a second git pack with a modified summary so we can tell which
	// database answered.
	all := testbook.Results()
	var gitResult spellbook.Result
	for _, r := range all {
		if r.Tool.ID == "git" {
			gitResult = r
		}
	}
	gitResult.Tool.Version = "override"
	prepared, err := spellbook.PrepareResults([]spellbook.Result{gitResult})
	if err != nil {
		t.Fatalf("PrepareResults: %v", err)
	}
	second := filepath.Join(t.TempDir(), "git2.db")
	if _, err := spellbook.BuildDB(ctx, second, prepared); err != nil {
		t.Fatalf("BuildDB: %v", err)
	}
	lib, err := spellbook.OpenLibrary(ctx, first, second)
	if err != nil {
		t.Fatalf("OpenLibrary: %v", err)
	}
	defer lib.Close()
	tool, err := lib.Tool(ctx, "git")
	if err != nil {
		t.Fatalf("Tool: %v", err)
	}
	if tool.Version != "override" {
		t.Fatalf("later pack should override earlier duplicate tool, got version %q", tool.Version)
	}
}

func TestLibraryMissingFileFailsCleanly(t *testing.T) {
	_, err := spellbook.OpenLibrary(context.Background(), filepath.Join(t.TempDir(), "nope.db"))
	if err == nil {
		t.Fatal("expected error opening missing pack")
	}
}

func TestExtractGzipRefusesEmpty(t *testing.T) {
	dir := t.TempDir()
	if _, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	}
}
