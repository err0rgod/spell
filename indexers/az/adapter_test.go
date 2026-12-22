package az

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
	t.Fatalf("az: entry %q not found", path)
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
// validation, metadata, and representative entries.
func TestIndex(t *testing.T) {
	a := New()
	if a.ID() != "az" {
		t.Fatalf("ID() = %q, want az", a.ID())
	}
	res, err := a.Index(context.Background(), fixtureDir)
	if err != nil {
		t.Fatalf("Index: %v", err)
	}

	if res.Tool.ID != "az" || res.Tool.Name != "az" {
		t.Errorf("tool identity = %q/%q, want az/az", res.Tool.ID, res.Tool.Name)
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

	vmList := findEntry(t, res.Entries, "vm list")
	if vmList.Summary == "" {
		t.Error("az vm list summary is empty")
	}
	rg, ok := hasFlag(vmList, "resource-group")
	if !ok {
		t.Error("az vm list missing --resource-group flag")
	} else if rg.Short != "g" {
		t.Errorf("az vm list --resource-group short = %q, want g", rg.Short)
	}
	if _, ok := hasFlag(vmList, "debug"); !ok {
		t.Error("az vm list missing global --debug flag")
	} else {
		f, _ := hasFlag(vmList, "debug")
		if !f.Global {
			t.Error("az vm list --debug is not marked global")
		}
		if f.Type != "bool" {
			t.Errorf("az vm list --debug type = %q, want bool", f.Type)
		}
	}
	if len(vmList.Examples) == 0 {
		t.Error("az vm list has no parsed examples")
	}

	groupDelete := findEntry(t, res.Entries, "group delete")
	if len(groupDelete.RiskHints) == 0 {
		t.Error("az group delete missing destructive risk hint")
	}
	findEntry(t, res.Entries, "group create")

	if _, ok := hasFlag(findEntry(t, res.Entries, "vm list"), "show-details"); !ok {
		t.Error("az vm list missing --show-details flag")
	}
	findEntry(t, res.Entries, "aks get-credentials")
	findEntry(t, res.Entries, "storage account list")
	findEntry(t, res.Entries, "keyvault secret set")
	findEntry(t, res.Entries, "network vnet create")
	findEntry(t, res.Entries, "config set")

	// Summary-only entries derived from captured group pages must exist for
	// well-known commands whose leaf page was not captured.
	if e := findEntry(t, res.Entries, "vm capture"); e.Summary == "" || len(e.Flags) != 0 {
		t.Errorf("az vm capture summary-only entry unexpected: summary %q flags %d", e.Summary, len(e.Flags))
	}
}

// TestIndexDeterministic verifies Index produces identical results across
// repeated runs.
func TestIndexDeterministic(t *testing.T) {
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

// TestManualRefresh recaptures fixtures from the pinned azure-cli install.
// It is skipped unless SPELL_REFRESH_AZ=1 because Refresh runs the az
// binary. Usage:
//
//	SPELL_REFRESH_AZ=1 go test ./indexers/az -run TestManualRefresh
func TestManualRefresh(t *testing.T) {
	if os.Getenv("SPELL_REFRESH_AZ") != "1" {
		t.Skip("set SPELL_REFRESH_AZ=1 to recapture fixtures from the pinned az install")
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
