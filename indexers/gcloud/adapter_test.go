package gcloud

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"spell/internal/spellbook"
)

// fixtureDir is the committed fixture directory relative to the package.
const fixtureDir = "fixtures"

// findEntry locates an entry by its path string.
func findEntry(t *testing.T, entries []spellbook.Entry, path string) spellbook.Entry {
	t.Helper()
	for _, e := range entries {
		if e.PathString() == path {
			return e
		}
	}
	t.Fatalf("gcloud: entry %q not found", path)
	return spellbook.Entry{}
}

// hasFlag reports whether an entry declares the named flag.
func hasFlag(e spellbook.Entry, name string) (spellbook.Flag, bool) {
	for _, f := range e.Flags {
		if f.Name == name {
			return f, true
		}
	}
	return spellbook.Flag{}, false
}

// TestIndex exercises the committed fixtures end to end: offline indexing,
// validation, metadata, wide flags, and representative entries.
func TestIndex(t *testing.T) {
	if _, err := os.Stat(filepath.Join(fixtureDir, "meta.json")); err != nil {
		t.Skip("gcloud fixtures are not captured yet; run SPELL_REFRESH_GCLOUD=1 go test ./indexers/gcloud -run TestManualRefresh")
	}
	a := New()
	if a.ID() != "gcloud" {
		t.Fatalf("ID() = %q, want gcloud", a.ID())
	}
	res, err := a.Index(context.Background(), fixtureDir)
	if err != nil {
		t.Fatalf("Index: %v", err)
	}

	if res.Tool.ID != "gcloud" || res.Tool.Name != "gcloud" {
		t.Errorf("tool identity = %q/%q, want gcloud/gcloud", res.Tool.ID, res.Tool.Name)
	}
	if res.Tool.Version == "" {
		t.Error("tool version is empty")
	}
	if res.Tool.SourceKind != "docs" {
		t.Errorf("source kind = %q, want docs", res.Tool.SourceKind)
	}
	if res.Tool.SourceRef == "" {
		t.Error("source ref is empty")
	}
	if res.Tool.AdapterVersion == "" {
		t.Error("adapter version is empty")
	}
	if len(res.Entries) < 100 {
		t.Errorf("entry count = %d, want at least 100", len(res.Entries))
	}

	ids := make(map[string]bool, len(res.Entries))
	for _, e := range res.Entries {
		if err := e.Validate(); err != nil {
			t.Errorf("entry %s: validate: %v", e.ID, err)
			continue
		}
		if ids[e.ID] {
			t.Errorf("duplicate entry id %s", e.ID)
		}
		ids[e.ID] = true
		if e.Summary == "" {
			t.Errorf("entry %s: empty summary", e.ID)
		}
	}

	root := findEntry(t, res.Entries, "")
	if len(root.Path) != 0 {
		t.Errorf("root entry path = %v, want empty", root.Path)
	}
	if root.Summary == "" {
		t.Error("root entry summary is empty")
	}
	if _, ok := hasFlag(root, "project"); !ok {
		t.Error("root entry missing wide flag --project")
	}

	instList := findEntry(t, res.Entries, "compute instances list")
	if instList.Summary == "" {
		t.Error("gcloud compute instances list summary is empty")
	}
	if instList.Synopsis == "" || len(instList.Usage) == 0 {
		t.Error("gcloud compute instances list missing synopsis")
	}
	for _, flag := range []string{"filter", "limit", "uri"} {
		if _, ok := hasFlag(instList, flag); !ok {
			t.Errorf("gcloud compute instances list missing --%s flag", flag)
		}
	}
	if _, ok := hasFlag(instList, "project"); !ok {
		t.Error("gcloud compute instances list missing wide flag --project")
	} else {
		f, _ := hasFlag(instList, "project")
		if !f.Global {
			t.Error("gcloud compute instances list --project is not marked global")
		}
		if f.Description == "" {
			t.Error("gcloud wide flag --project has no description")
		}
	}
	if len(instList.Examples) == 0 {
		t.Error("gcloud compute instances list has no parsed examples")
	}

	storageLs := findEntry(t, res.Entries, "storage ls")
	if storageLs.Summary == "" {
		t.Error("gcloud storage ls summary is empty")
	}

	configSet := findEntry(t, res.Entries, "config set")
	if _, ok := hasFlag(configSet, "assignment"); !ok {
		t.Error("gcloud config set missing --assignment flag")
	}

	projDescribe := findEntry(t, res.Entries, "projects describe")
	if len(projDescribe.Args) == 0 {
		t.Error("gcloud projects describe missing positional argument")
	} else if projDescribe.Args[0].Name == "" {
		t.Error("gcloud projects describe positional argument has no name")
	}

	groupDelete := findEntry(t, res.Entries, "compute instances delete")
	if len(groupDelete.RiskHints) == 0 {
		t.Error("gcloud compute instances delete missing destructive risk hint")
	}

	// Summary-only entries derived from captured group pages must exist for
	// well-known commands whose leaf page was not captured.
	if e := findEntry(t, res.Entries, "compute instances bulk-delete"); e.Summary == "" || len(e.Flags) != 0 {
		t.Errorf("gcloud compute instances bulk-delete summary-only entry unexpected: summary %q flags %d", e.Summary, len(e.Flags))
	}
}

// TestIndexDeterministic verifies Index produces identical results across
// repeated runs.
func TestIndexDeterministic(t *testing.T) {
	if _, err := os.Stat(filepath.Join(fixtureDir, "meta.json")); err != nil {
		t.Skip("gcloud fixtures are not captured yet")
	}
	a := New()
	first, err := a.Index(context.Background(), fixtureDir)
	if err != nil {
		t.Fatalf("Index: %v", err)
	}
	second, err := a.Index(context.Background(), fixtureDir)
	if err != nil {
		t.Fatalf("Index: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Error("Index output changed between runs")
	}
}

// TestMissingFixtureErrors verifies Index fails cleanly without fixtures.
func TestMissingFixtureErrors(t *testing.T) {
	a := New()
	empty := t.TempDir()
	if _, err := a.Index(context.Background(), empty); err == nil {
		t.Error("Index on empty fixture dir should fail")
	}
}

// TestManualRefresh recaptures fixtures from the pinned cloud.google.com
// reference pages. It is skipped unless SPELL_REFRESH_GCLOUD=1 because
// Refresh performs network access. Usage:
//
//	SPELL_REFRESH_GCLOUD=1 go test ./indexers/gcloud -run TestManualRefresh
func TestManualRefresh(t *testing.T) {
	if os.Getenv("SPELL_REFRESH_GCLOUD") != "1" {
		t.Skip("set SPELL_REFRESH_GCLOUD=1 to recapture fixtures from the pinned reference pages")
	}
	dir, err := filepath.Abs(fixtureDir)
	if err != nil {
		t.Fatalf("resolve fixture dir: %v", err)
	}
	a := New()
	err = a.Refresh(context.Background(), dir, func(format string, args ...any) {
		t.Log(fmt.Sprintf(format, args...))
	})
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
}
