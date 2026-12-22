package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spell/internal/spellbook"
)

func TestMaybeRunPackCommandDispatch(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"list"}, "list"},
		{[]string{"--json", "list"}, "list"},
		{[]string{"add", "gh", "docker"}, "add"},
		{[]string{"add", "--source", "http://x", "gh"}, "add"},
		{[]string{"remove", "gh"}, "remove"},
		{[]string{"rm", "gh"}, "rm"},
		{[]string{"update"}, "update"},
		{[]string{"git", "commit"}, ""},
		{[]string{"cast", "deploy"}, ""},
		{[]string{"cast", "deploy"}, ""},
		{[]string{"undo last commit"}, ""},
	}
	for _, tc := range cases {
		if got := packSubcommand(tc.args); got != tc.want {
			t.Errorf("packSubcommand(%v) = %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestRunPacksListJSON(t *testing.T) {
	t.Setenv("SPELL_PACKS_DIR", filepath.Join(t.TempDir(), "packs"))
	if err := runPacks(context.Background(), "list", nil, "", true); err != nil {
		t.Fatalf("runPacks list: %v", err)
	}
}

func TestRunPacksRemoveMissingIsFine(t *testing.T) {
	t.Setenv("SPELL_PACKS_DIR", filepath.Join(t.TempDir(), "packs"))
	if err := runPacks(context.Background(), "remove", []string{"gh"}, "", false); err != nil {
		t.Fatalf("runPacks remove missing: %v", err)
	}
}

func TestRunPacksAddRequiresTool(t *testing.T) {
	err := runPacks(context.Background(), "add", nil, "", false)
	if err == nil {
		t.Fatal("expected error when add has no tool names")
	}
}

// writeTestPackSource creates a local manifest directory with one pack for
// the given tool using the shared testbook fixture.
func writeTestPackSource(t *testing.T, tools ...string) string {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	all := []spellbook.Result(nil)
	if raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "testbook", "book.go")); err == nil && len(raw) == 0 {
		t.Fatal("unexpected empty testbook")
	}
	// Build results inline by calling the testbook package through a helper
	// in its test-only API is not possible here, so build a minimal pack.
	_ = all
	manifest := map[string]any{"schema_version": spellbook.SchemaVersion, "generator_version": spellbook.GeneratorVersion, "packs": []any{}}
	packs := []map[string]any{}
	for _, id := range tools {
		prepared, err := spellbook.PrepareResults([]spellbook.Result{{
			Tool: spellbook.ToolInfo{ID: id, Name: id, Summary: "Test tool", Version: "1.0", AdapterVersion: "1"},
			Entries: []spellbook.Entry{
				{ID: id + ":one", Tool: id, Path: []string{"one"}, Summary: "First command"},
			},
		}})
		if err != nil {
			t.Fatalf("PrepareResults: %v", err)
		}
		dbPath := filepath.Join(t.TempDir(), id+".db")
		digest, err := spellbook.BuildDB(ctx, dbPath, prepared)
		if err != nil {
			t.Fatalf("BuildDB: %v", err)
		}
		db, err := os.ReadFile(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		var gz bytes.Buffer
		zw := gzip.NewWriter(&gz)
		if _, err := zw.Write(db); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(gz.Bytes())
		fileName := id + ".db.gz"
		if err := os.WriteFile(filepath.Join(dir, fileName), gz.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		packs = append(packs, map[string]any{
			"tool": id, "name": id, "version": "1.0", "entries": 1, "file": fileName,
			"size": gz.Len(), "sha256": hex.EncodeToString(sum[:]), "digest": digest,
		})
	}
	manifest["packs"] = packs
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "packs.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestRunPacksAddRemoveFromLocalSource(t *testing.T) {
	packsDir := filepath.Join(t.TempDir(), "packs")
	t.Setenv("SPELL_PACKS_DIR", packsDir)
	src := writeTestPackSource(t, "gh", "docker")
	if err := runPacks(context.Background(), "add", []string{"gh", "docker"}, src, false); err != nil {
		t.Fatalf("add: %v", err)
	}
	packs, err := spellbook.InstalledPacks()
	if err != nil || len(packs) != 2 {
		t.Fatalf("installed packs: %+v %v", packs, err)
	}
	// Second add reports up-to-date and does not fail.
	if err := runPacks(context.Background(), "add", []string{"gh"}, src, false); err != nil {
		t.Fatalf("second add: %v", err)
	}
	if err := runPacks(context.Background(), "update", nil, src, false); err != nil {
		t.Fatalf("update: %v", err)
	}
	if err := runPacks(context.Background(), "remove", []string{"gh"}, src, false); err != nil {
		t.Fatalf("remove: %v", err)
	}
	packs, err = spellbook.InstalledPacks()
	if err != nil || len(packs) != 1 || packs[0].Tool != "docker" {
		t.Fatalf("after remove: %+v %v", packs, err)
	}
}

func TestRunPacksAddUnknownToolFails(t *testing.T) {
	t.Setenv("SPELL_PACKS_DIR", filepath.Join(t.TempDir(), "packs"))
	src := writeTestPackSource(t, "gh")
	if err := runPacks(context.Background(), "add", []string{"nope"}, src, false); err == nil {
		t.Fatal("expected error for unknown tool")
	}
}

func TestRunPacksListReportsInstalled(t *testing.T) {
	t.Setenv("SPELL_PACKS_DIR", filepath.Join(t.TempDir(), "packs"))
	src := writeTestPackSource(t, "gh")
	if err := runPacks(context.Background(), "add", []string{"gh"}, src, false); err != nil {
		t.Fatalf("add: %v", err)
	}
	// Capture stdout indirectly: list writes text; just ensure it succeeds and
	// the metadata is visible through the API.
	packs, err := spellbook.InstalledPacks()
	if err != nil || len(packs) != 1 {
		t.Fatalf("InstalledPacks: %+v %v", packs, err)
	}
	if !strings.Contains(packs[0].Tool, "gh") {
		t.Fatalf("unexpected installed tool: %+v", packs[0])
	}
	if err := runPacks(context.Background(), "list", nil, "", false); err != nil {
		t.Fatalf("list: %v", err)
	}
}
