package netlify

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
	if len(res.Entries) < 60 {
		t.Fatalf("expected the captured command tree, got %d entries", len(res.Entries))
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
	for _, id := range []string{"netlify", "netlify:env:get", "netlify:database:migrations:apply"} {
		if !seen[id] {
			t.Errorf("expected entry %q in the command tree", id)
		}
	}
}

func TestToolMetadata(t *testing.T) {
	res := indexFixtures(t)
	tool := res.Tool
	if tool.ID != "netlify" {
		t.Errorf("tool id = %q, want netlify", tool.ID)
	}
	if tool.Name != "netlify" {
		t.Errorf("tool name = %q, want netlify", tool.Name)
	}
	if tool.Version != "27.33.0" {
		t.Errorf("tool version = %q, want 27.33.0", tool.Version)
	}
	if len(tool.Aliases) != 1 || tool.Aliases[0] != "ntl" {
		t.Errorf("tool aliases = %v, want [ntl]", tool.Aliases)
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
	root := mustFind(t, res, "netlify")
	if len(root.Path) != 0 {
		t.Errorf("root path = %v, want empty", root.Path)
	}
	if root.Summary != "Netlify CLI" {
		t.Errorf("root summary = %q, want \"Netlify CLI\"", root.Summary)
	}
	if root.Usage == nil || root.Usage[0] != "netlify [COMMAND]" {
		t.Errorf("root usage = %v, want the documented usage line", root.Usage)
	}
}

func TestDeployEntry(t *testing.T) {
	res := indexFixtures(t)
	deploy := mustFind(t, res, "netlify:deploy")
	dir := mustFlag(t, deploy, "dir")
	if dir.Short != "d" || dir.Type != "path" {
		t.Errorf("dir flag = %+v, want short d and type path", dir)
	}
	prod := mustFlag(t, deploy, "prod")
	if prod.Short != "p" || prod.Type != "bool" || prod.Default != "false" {
		t.Errorf("prod flag = %+v, want short p, type bool, default false", prod)
	}
	if !strings.Contains(deploy.Synopsis, "netlify deploy") {
		t.Errorf("deploy synopsis = %q", deploy.Synopsis)
	}
	if len(deploy.Examples) == 0 {
		t.Errorf("deploy entry has no examples")
	}
	for _, ex := range deploy.Examples {
		if !strings.HasPrefix(ex.Command, "netlify") {
			t.Errorf("example command %q does not start with the binary name", ex.Command)
		}
	}
}

func TestEnvGetEntry(t *testing.T) {
	res := indexFixtures(t)
	get := mustFind(t, res, "netlify:env:get")
	if get.Summary == "" {
		t.Fatalf("env:get entry has an empty summary")
	}
	var name *spellbook.Arg
	for i := range get.Args {
		if get.Args[i].Name == "name" {
			name = &get.Args[i]
			break
		}
	}
	if name == nil {
		t.Fatalf("env:get entry has no name argument: %+v", get.Args)
	}
	if !name.Required {
		t.Errorf("env:get name argument should be required")
	}
	if name.Description == "" {
		t.Errorf("env:get name argument has no description")
	}
}

func TestColonSubcommands(t *testing.T) {
	res := indexFixtures(t)
	get := mustFind(t, res, "netlify:env:get")
	if len(get.Path) != 2 || get.Path[0] != "env" || get.Path[1] != "get" {
		t.Errorf("env:get path = %v, want [env get]", get.Path)
	}
	// The parent listing description should be preferred as the summary.
	if get.Summary != "Get resolved value of specified environment variable (includes netlify.toml)" {
		t.Errorf("env:get summary = %q", get.Summary)
	}
}

func TestRiskHintsAndIntent(t *testing.T) {
	res := indexFixtures(t)
	del := mustFind(t, res, "netlify:sites:delete")
	if len(del.RiskHints) == 0 || del.RiskHints[0] != "destructive" {
		t.Errorf("sites:delete risk hints = %v, want destructive", del.RiskHints)
	}
	env := mustFind(t, res, "netlify:env")
	for _, keyword := range []string{"env", "environment", "variables"} {
		if !containsWord(env.Intent, keyword) {
			t.Errorf("env intent %q lacks %q", env.Intent, keyword)
		}
	}
	unlink := mustFind(t, res, "netlify:unlink")
	if len(unlink.RiskHints) != 0 {
		t.Errorf("unlink only removes local state; unexpected risk hints %v", unlink.RiskHints)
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
