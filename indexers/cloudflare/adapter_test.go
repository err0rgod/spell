package cloudflare

import (
	"context"
	"encoding/json"
	"fmt"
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
	if res.Tool.ID != "cloudflare" {
		t.Errorf("tool id = %q, want cloudflare", res.Tool.ID)
	}
	if res.Tool.Name != "cloudflare" {
		t.Errorf("tool name = %q, want cloudflare", res.Tool.Name)
	}
	foundAlias := false
	for _, a := range res.Tool.Aliases {
		if a == "cf" {
			foundAlias = true
		}
	}
	if !foundAlias {
		t.Errorf("tool aliases %v do not include cf", res.Tool.Aliases)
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
	if res.Tool.AdapterVersion == "" {
		t.Error("adapter version is empty")
	}
	if !strings.Contains(res.Tool.Summary, "Cloudflare CLI") {
		t.Errorf("tool summary %q does not describe the Cloudflare CLI", res.Tool.Summary)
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
	if root.Synopsis != "cf <command> [options]" {
		t.Errorf("root synopsis = %q", root.Synopsis)
	}
	if len(root.Usage) == 0 {
		t.Error("root usage is empty")
	}
	if _, ok := lookupFlag(root, "quiet"); !ok {
		t.Error("root is missing the quiet global flag")
	}
	if f, ok := lookupFlag(root, "help"); ok {
		if !f.Global {
			t.Error("root help flag is not marked global")
		}
	} else {
		t.Error("root is missing the help global flag")
	}
}

func TestRepresentativeEntries(t *testing.T) {
	res := loadResult(t)

	// A deeply nested read command with a rich option set.
	list := findEntry(t, res, "dns", "records", "list")
	if list.Synopsis != "cf dns records list" {
		t.Errorf("dns records list synopsis = %q", list.Synopsis)
	}
	if f, ok := lookupFlag(list, "type"); ok {
		if !strings.Contains(f.Description, "Allowed values") {
			t.Errorf("dns records list --type description %q misses allowed values", f.Description)
		}
	} else {
		t.Error("dns records list is missing the type flag")
	}
	if f, ok := lookupFlag(list, "per-page"); ok {
		if f.Type != "number" {
			t.Errorf("dns records list --per-page type = %q, want number", f.Type)
		}
	} else {
		t.Error("dns records list is missing the per-page flag")
	}
	if f, ok := lookupFlag(list, "dry-run"); ok {
		if f.Default != "false" {
			t.Errorf("dns records list --dry-run default = %q, want false", f.Default)
		}
	} else {
		t.Error("dns records list is missing the dry-run flag")
	}
	if !strings.Contains(list.Intent, "zone") {
		t.Errorf("dns records list intent %q misses the zone synonym", list.Intent)
	}

	// A DNS record creation command survives the capture budget.
	createRecord := findEntry(t, res, "dns", "records", "create")
	if createRecord.Synopsis != "cf dns records create" {
		t.Errorf("dns records create synopsis = %q", createRecord.Synopsis)
	}
	if !strings.Contains(createRecord.Summary, "DNS Record") {
		t.Errorf("dns records create summary = %q", createRecord.Summary)
	}

	// A top-level group with nested commands and global flags.
	workers := findEntry(t, res, "workers")
	if !strings.Contains(workers.Summary, "serverless") {
		t.Errorf("workers summary %q misses the source description", workers.Summary)
	}
	if f, ok := lookupFlag(workers, "profile"); ok {
		if !f.Global {
			t.Error("workers profile flag is not marked global")
		}
	} else {
		t.Error("workers is missing the profile global flag")
	}
	if !strings.Contains(workers.Intent, "functions") {
		t.Errorf("workers intent %q misses the functions synonym", workers.Intent)
	}

	// Another top-level group; its own options section is empty but the
	// global flags section must be parsed.
	pages := findEntry(t, res, "pages")
	if len(pages.Flags) == 0 {
		t.Error("pages has no parsed flags")
	}
	for _, f := range pages.Flags {
		if !f.Global {
			t.Errorf("pages flag %s is not marked global", f.Name)
		}
	}

	// A leaf command whose help documents examples.
	complete := findEntry(t, res, "complete")
	if len(complete.Examples) == 0 {
		t.Fatal("complete has no parsed examples")
	}
	for _, ex := range complete.Examples {
		if !strings.HasPrefix(ex.Command, "cf complete") {
			t.Errorf("complete example command %q is not grounded", ex.Command)
		}
	}

	// A destructive nested command is present through the seed capture.
	del := findEntry(t, res, "workers", "delete")
	destructive := false
	for _, hint := range del.RiskHints {
		if hint == "destructive" {
			destructive = true
		}
	}
	if !destructive {
		t.Errorf("workers delete risk hints %v miss destructive", del.RiskHints)
	}

	// Positional arguments are documented for deploy.
	deploy := findEntry(t, res, "deploy")
	foundArg := false
	for _, a := range deploy.Args {
		if a.Name == "directory" {
			foundArg = true
		}
	}
	if !foundArg {
		t.Errorf("deploy args %v miss the documented directory positional", deploy.Args)
	}

	// The schema positional is variadic per its synopsis placeholder.
	schema := findEntry(t, res, "schema")
	variadic := false
	for _, a := range schema.Args {
		if a.Name == "command" && a.Variadic {
			variadic = true
		}
	}
	if !variadic {
		t.Errorf("schema args %v miss the variadic command positional", schema.Args)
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
		i := 0
		for i < len(first) && i < len(second) && first[i] == second[i] {
			i++
		}
		start := i - 80
		if start < 0 {
			start = 0
		}
		end := i + 80
		if end > len(first) {
			end = len(first)
		}
		t.Fatalf("Index is not deterministic; first difference near offset %d:\n%s", i,
			fmt.Sprintf("first:  %s\nsecond: %s", first[start:end], second[start:min(end, len(second))]))
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
