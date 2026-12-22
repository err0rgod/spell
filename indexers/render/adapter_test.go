package render

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"spell/internal/spellbook"
)

// loadResult indexes the committed fixtures once per test via a helper.
func loadResult(t *testing.T) spellbook.Result {
	t.Helper()
	ad := New()
	res, err := ad.Index(context.Background(), "fixtures")
	if err != nil {
		t.Fatalf("Index: %v", err)
	}
	return res
}

// findEntry returns the entry for a command path or fails the test.
func findEntry(t *testing.T, res spellbook.Result, path ...string) spellbook.Entry {
	t.Helper()
	want := spellbook.NewID(toolID, path...)
	for _, e := range res.Entries {
		if e.ID == want {
			return e
		}
	}
	t.Fatalf("entry %q not found", want)
	return spellbook.Entry{}
}

// lookupFlag returns the named flag of an entry.
func lookupFlag(e spellbook.Entry, name string) (spellbook.Flag, bool) {
	for _, f := range e.Flags {
		if f.Name == name {
			return f, true
		}
	}
	return spellbook.Flag{}, false
}

func TestIndexMetadata(t *testing.T) {
	res := loadResult(t)
	if res.Tool.ID != "render" {
		t.Errorf("tool id = %q, want render", res.Tool.ID)
	}
	if res.Tool.Name != "render" {
		t.Errorf("tool name = %q, want render", res.Tool.Name)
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
	if !strings.Contains(res.Tool.Summary, "Render") {
		t.Errorf("tool summary %q does not describe Render", res.Tool.Summary)
	}
}

func TestIndexEntriesValidate(t *testing.T) {
	res := loadResult(t)
	if len(res.Entries) < 100 {
		t.Fatalf("expected the captured tree to yield at least 100 entries, got %d", len(res.Entries))
	}
	seen := make(map[string]bool, len(res.Entries))
	rootSeen := false
	for _, e := range res.Entries {
		if err := e.Validate(); err != nil {
			t.Fatalf("entry %s does not validate: %v", e.ID, err)
		}
		if seen[e.ID] {
			t.Fatalf("duplicate entry id %s", e.ID)
		}
		seen[e.ID] = true
		if e.Tool != toolID {
			t.Fatalf("entry %s has tool %q", e.ID, e.Tool)
		}
		if strings.TrimSpace(e.Summary) == "" {
			t.Fatalf("entry %s has an empty summary", e.ID)
		}
		if len(e.Path) == 0 {
			rootSeen = true
		}
		if e.SourceRef == "" {
			t.Fatalf("entry %s has an empty source ref", e.ID)
		}
	}
	if !rootSeen {
		t.Fatal("root entry with an empty path is missing")
	}
}

func TestRootEntry(t *testing.T) {
	res := loadResult(t)
	root := findEntry(t, res)
	if root.ID != toolID {
		t.Errorf("root id = %q, want %q", root.ID, toolID)
	}
	if len(root.Path) != 0 {
		t.Errorf("root path = %v, want empty", root.Path)
	}
	if root.Synopsis != "render <subcommand> [flags]" {
		t.Errorf("root synopsis = %q", root.Synopsis)
	}
	if !strings.Contains(root.Summary, "Interact with resources") {
		t.Errorf("root summary = %q", root.Summary)
	}
	if f, ok := lookupFlag(root, "output"); ok {
		if f.Type != "format" {
			t.Errorf("root output flag type = %q, want format", f.Type)
		}
		if f.Short != "o" {
			t.Errorf("root output flag short = %q, want o", f.Short)
		}
		if f.Global {
			t.Error("root output flag is marked global on the root entry")
		}
	} else {
		t.Error("root is missing the output flag")
	}
	if _, ok := lookupFlag(root, "confirm"); !ok {
		t.Error("root is missing the confirm flag")
	}
}

func TestRepresentativeEntries(t *testing.T) {
	res := loadResult(t)

	// deploys group and its create subcommand with parsed flags.
	deploys := findEntry(t, res, "deploys")
	if deploys.Summary != "List, create, and cancel deploys" {
		t.Errorf("deploys summary = %q", deploys.Summary)
	}
	create := findEntry(t, res, "deploys", "create")
	if create.Synopsis != "render deploys create [serviceID] [flags]" {
		t.Errorf("deploys create synopsis = %q", create.Synopsis)
	}
	if f, ok := lookupFlag(create, "clear-cache"); ok {
		if f.Type != "boolean" {
			t.Errorf("deploys create --clear-cache type = %q, want boolean", f.Type)
		}
	} else {
		t.Error("deploys create is missing the clear-cache flag")
	}
	if f, ok := lookupFlag(create, "commit"); ok {
		if f.Type != "commit_id" {
			t.Errorf("deploys create --commit type = %q, want commit_id", f.Type)
		}
	} else {
		t.Error("deploys create is missing the commit flag")
	}
	if f, ok := lookupFlag(create, "output"); ok {
		if !f.Global {
			t.Error("deploys create output flag is not marked global")
		}
	} else {
		t.Error("deploys create is missing the output flag")
	}
	if len(create.Args) == 0 || create.Args[0].Name != "serviceID" {
		t.Errorf("deploys create args %v miss the serviceID positional", create.Args)
	}
	if len(create.Examples) == 0 {
		t.Error("deploys create has no parsed examples")
	}
	for _, ex := range create.Examples {
		if !strings.HasPrefix(ex.Command, "render deploys create") {
			t.Errorf("deploys create example command %q is not grounded", ex.Command)
		}
	}

	// services group and its delete subcommand.
	services := findEntry(t, res, "services")
	if !strings.Contains(services.Summary, "List services and datastores") {
		t.Errorf("services summary = %q", services.Summary)
	}
	if f, ok := lookupFlag(services, "environment-ids"); ok {
		if f.Type != "env_ids" {
			t.Errorf("services --environment-ids type = %q, want env_ids", f.Type)
		}
	} else {
		t.Error("services is missing the environment-ids flag")
	}
	del := findEntry(t, res, "services", "delete")
	destructive := false
	for _, hint := range del.RiskHints {
		if hint == "destructive" {
			destructive = true
		}
	}
	if !destructive {
		t.Errorf("services delete risk hints %v miss destructive", del.RiskHints)
	}
	if f, ok := lookupFlag(del, "output"); ok {
		if !f.Global || f.Type != "format" {
			t.Errorf("services delete output flag global=%v type=%q", f.Global, f.Type)
		}
	} else {
		t.Error("services delete is missing the output flag")
	}
	if len(del.Args) == 0 || del.Args[0].Name != "serviceID|serviceName" || !del.Args[0].Required {
		t.Errorf("services delete args %v miss the required service positional", del.Args)
	}

	// The keyvalues listing alias is stripped from the summary and surfaced in
	// the intent keywords.
	kv := findEntry(t, res, "keyvalues")
	if strings.Contains(kv.Summary, "alias") {
		t.Errorf("keyvalues summary %q still contains the alias note", kv.Summary)
	}
	if !strings.Contains(kv.Intent, "kv") {
		t.Errorf("keyvalues intent %q misses the kv alias", kv.Intent)
	}

	// logs keeps short flags and multi-value placeholders.
	logs := findEntry(t, res, "logs")
	if f, ok := lookupFlag(logs, "resources"); ok {
		if f.Short != "r" || f.Type != "resource_ids" {
			t.Errorf("logs --resources short=%q type=%q", f.Short, f.Type)
		}
	} else {
		t.Error("logs is missing the resources flag")
	}
}

func TestDestructiveHintsPresent(t *testing.T) {
	res := loadResult(t)
	count := 0
	for _, e := range res.Entries {
		for _, hint := range e.RiskHints {
			if hint == "destructive" {
				count++
			}
		}
	}
	if count == 0 {
		t.Fatal("no entry carries a destructive risk hint")
	}
}

func TestIndexIsDeterministic(t *testing.T) {
	first, err := json.Marshal(loadResult(t))
	if err != nil {
		t.Fatalf("marshal first result: %v", err)
	}
	second, err := json.Marshal(loadResult(t))
	if err != nil {
		t.Fatalf("marshal second result: %v", err)
	}
	if string(first) != string(second) {
		t.Fatal("Index is not deterministic")
	}
}
