package generate_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spell/internal/generate"
	"spell/internal/spellbook"
)

// fakeAdapter is a minimal adapter used to exercise the generator.
type fakeAdapter struct {
	id      string
	version string
	entries []spellbook.Entry
}

func (f *fakeAdapter) ID() string { return f.id }

func (f *fakeAdapter) Index(ctx context.Context, fixtureDir string) (spellbook.Result, error) {
	return spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID: f.id, Name: f.id, Summary: "Fake tool", Version: f.version,
			SourceKind: "help", SourceRef: "fixture:" + f.id,
		},
		Entries: f.entries,
	}, nil
}

func (f *fakeAdapter) Refresh(ctx context.Context, fixtureDir string, logf func(string, ...any)) error {
	if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(fixtureDir, "meta.json"), []byte(`{"tool":"`+f.id+`"}`), 0o644)
}

func TestRunBuildsSnapshotAndDigest(t *testing.T) {
	root := t.TempDir()
	adapter := &fakeAdapter{
		id: "demo", version: "1.0",
		entries: []spellbook.Entry{
			{ID: "demo:one", Tool: "demo", Path: []string{"one"}, Summary: "First command", Intent: "one first"},
			{ID: "demo:two", Tool: "demo", Path: []string{"two"}, Summary: "Second command"},
		},
	}
	var logs []string
	res, err := generate.Run(context.Background(), generate.Options{
		Root:     root,
		Adapters: []spellbook.Adapter{adapter},
		Logf:     func(format string, args ...any) { logs = append(logs, strings.TrimSpace(format)) },
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Total != 2 || len(res.Tools) != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Digest == "" || res.OutputPath == "" {
		t.Fatalf("missing digest/output: %+v", res)
	}
	if _, err := os.Stat(res.OutputPath); err != nil {
		t.Fatalf("snapshot missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "spellbookdata", "spellbook.db")); err != nil {
		t.Fatalf("database missing: %v", err)
	}

	// Deterministic rebuild produces the same digest.
	res2, err := generate.Run(context.Background(), generate.Options{Root: root, Adapters: []spellbook.Adapter{adapter}})
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if res2.Digest != res.Digest {
		t.Fatalf("digest changed: %s vs %s", res.Digest, res2.Digest)
	}
}

func TestRunCheckVerifiesSnapshot(t *testing.T) {
	root := t.TempDir()
	adapter := &fakeAdapter{id: "demo", version: "1.0", entries: []spellbook.Entry{
		{ID: "demo:one", Tool: "demo", Path: []string{"one"}, Summary: "First command"},
	}}
	if _, err := generate.Run(context.Background(), generate.Options{Root: root, Adapters: []spellbook.Adapter{adapter}}); err != nil {
		t.Fatalf("initial Run: %v", err)
	}
	if _, err := generate.Run(context.Background(), generate.Options{Root: root, Adapters: []spellbook.Adapter{adapter}, Check: true}); err != nil {
		t.Fatalf("Check on fresh snapshot: %v", err)
	}

	// Changing fixture content must make Check fail.
	adapter.version = "2.0"
	adapter.entries[0].Summary = "Changed summary"
	if _, err := generate.Run(context.Background(), generate.Options{Root: root, Adapters: []spellbook.Adapter{adapter}, Check: true}); err == nil {
		t.Fatal("expected Check to fail after fixture change")
	}
}

func TestRunRejectsDuplicateAdapterIDs(t *testing.T) {
	root := t.TempDir()
	a := &fakeAdapter{id: "demo", version: "1", entries: []spellbook.Entry{
		{ID: "demo:one", Tool: "demo", Path: []string{"one"}, Summary: "First"},
	}}
	_, err := generate.Run(context.Background(), generate.Options{Root: root, Adapters: []spellbook.Adapter{a, a}})
	if err == nil || !strings.Contains(err.Error(), "duplicate adapter id") {
		t.Fatalf("expected duplicate adapter error, got %v", err)
	}
}

func TestRunRefreshWritesFixtures(t *testing.T) {
	root := t.TempDir()
	adapter := &fakeAdapter{id: "demo", version: "1", entries: []spellbook.Entry{
		{ID: "demo:one", Tool: "demo", Path: []string{"one"}, Summary: "First"},
	}}
	if _, err := generate.Run(context.Background(), generate.Options{Root: root, Adapters: []spellbook.Adapter{adapter}, Refresh: true}); err != nil {
		t.Fatalf("Run refresh: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "indexers", "demo", "fixtures", "meta.json")); err != nil {
		t.Fatalf("refresh did not write fixtures: %v", err)
	}
}

func TestRunOnlyFiltersAdapters(t *testing.T) {
	root := t.TempDir()
	a := &fakeAdapter{id: "alpha", version: "1", entries: []spellbook.Entry{
		{ID: "alpha:one", Tool: "alpha", Path: []string{"one"}, Summary: "First"},
	}}
	b := &fakeAdapter{id: "beta", version: "1", entries: []spellbook.Entry{
		{ID: "beta:one", Tool: "beta", Path: []string{"one"}, Summary: "First"},
	}}
	res, err := generate.Run(context.Background(), generate.Options{Root: root, Adapters: []spellbook.Adapter{a, b}, Only: []string{"beta"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Tools) != 1 || res.Tools[0].Tool != "beta" {
		t.Fatalf("only filter not applied: %+v", res.Tools)
	}
}
