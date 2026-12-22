package railway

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
	if len(res.Entries) < 300 {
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
	if !seen["railway"] {
		t.Fatalf("root entry \"railway\" is missing")
	}
}

func TestToolMetadata(t *testing.T) {
	res := indexFixtures(t)
	tool := res.Tool
	if tool.ID != "railway" {
		t.Errorf("tool id = %q, want railway", tool.ID)
	}
	if tool.Name != "railway" {
		t.Errorf("tool name = %q, want railway", tool.Name)
	}
	if tool.Version != "5.91.2" {
		t.Errorf("tool version = %q, want 5.91.2", tool.Version)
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
	root := mustFind(t, res, "railway")
	if len(root.Path) != 0 {
		t.Errorf("root path = %v, want empty", root.Path)
	}
	if root.Summary != "Interact with Railway via CLI" {
		t.Errorf("root summary = %q", root.Summary)
	}
	if root.Usage == nil || root.Usage[0] != "railway [COMMAND]" {
		t.Errorf("root usage = %v, want the documented usage line", root.Usage)
	}
	mustFlag(t, root, "help")
	mustFlag(t, root, "version")
}

func TestDeleteEntry(t *testing.T) {
	res := indexFixtures(t)
	del := mustFind(t, res, "railway:delete")
	if del.Synopsis != "railway delete [OPTIONS]" {
		t.Errorf("delete synopsis = %q", del.Synopsis)
	}
	project := mustFlag(t, del, "project")
	if project.Short != "p" || project.Type != "string" {
		t.Errorf("project flag = %+v, want short p and type string", project)
	}
	yes := mustFlag(t, del, "yes")
	if yes.Short != "y" || yes.Type != "bool" {
		t.Errorf("yes flag = %+v, want short y and type bool", yes)
	}
	if !hasRiskHint(del, "destructive") {
		t.Errorf("delete entry has no destructive risk hint: %v", del.RiskHints)
	}
	if len(del.Examples) == 0 {
		t.Errorf("delete entry has no examples")
	}
}

func TestAddEntryPossibleValues(t *testing.T) {
	res := indexFixtures(t)
	add := mustFind(t, res, "railway:add")
	database := mustFlag(t, add, "database")
	if !strings.Contains(database.Description, "possible values: postgres, mysql, redis, mongo") {
		t.Errorf("database flag description lacks possible values: %q", database.Description)
	}
	if database.Short != "d" {
		t.Errorf("database short = %q, want d", database.Short)
	}
}

func TestAPIEntryNextLineArgs(t *testing.T) {
	res := indexFixtures(t)
	api := mustFind(t, res, "railway:api")
	var query *spellbook.Arg
	for i := range api.Args {
		if api.Args[i].Name == "QUERY" {
			query = &api.Args[i]
			break
		}
	}
	if query == nil {
		t.Fatalf("api entry has no QUERY argument: %+v", api.Args)
	}
	if query.Required {
		t.Errorf("QUERY argument should be optional")
	}
	if query.Description == "" {
		t.Errorf("QUERY argument has no description")
	}
	file := mustFlag(t, api, "file")
	if file.Short != "f" {
		t.Errorf("file short = %q, want f", file.Short)
	}
}

func TestScaleFallbackSummary(t *testing.T) {
	res := indexFixtures(t)
	scale := mustFind(t, res, "railway:scale")
	if scale.Summary == "" {
		t.Errorf("scale entry has an empty summary")
	}
	if scale.Synopsis != "railway scale [OPTIONS] [REGION=REPLICAS]..." {
		t.Errorf("scale synopsis = %q", scale.Synopsis)
	}
}

func TestIntentKeywords(t *testing.T) {
	res := indexFixtures(t)
	up := mustFind(t, res, "railway:up")
	for _, keyword := range []string{"deploy", "publish"} {
		if !containsWord(up.Intent, keyword) {
			t.Errorf("up intent %q lacks %q", up.Intent, keyword)
		}
	}
	variable := mustFind(t, res, "railway:variable")
	for _, keyword := range []string{"env", "variables"} {
		if !containsWord(variable.Intent, keyword) {
			t.Errorf("variable intent %q lacks %q", variable.Intent, keyword)
		}
	}
}

func containsWord(list, word string) bool {
	for _, f := range strings.Fields(list) {
		if f == word {
			return true
		}
	}
	return false
}

func hasRiskHint(e spellbook.Entry, hint string) bool {
	for _, h := range e.RiskHints {
		if h == hint {
			return true
		}
	}
	return false
}
