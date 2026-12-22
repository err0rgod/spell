package vercel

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
	if len(res.Entries) < 700 {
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
		if strings.ContainsAny(e.Summary, "\t\n") {
			t.Errorf("entry %q summary is not normalized: %q", e.ID, e.Summary)
		}
	}
	if !seen["vercel"] {
		t.Fatalf("root entry \"vercel\" is missing")
	}
}

func TestToolMetadata(t *testing.T) {
	res := indexFixtures(t)
	tool := res.Tool
	if tool.ID != "vercel" {
		t.Errorf("tool id = %q, want vercel", tool.ID)
	}
	if tool.Name != "vercel" {
		t.Errorf("tool name = %q, want vercel", tool.Name)
	}
	if tool.Version != "69.7.0" {
		t.Errorf("tool version = %q, want 69.7.0", tool.Version)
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
	root := mustFind(t, res, "vercel")
	if len(root.Path) != 0 {
		t.Errorf("root path = %v, want empty", root.Path)
	}
	if root.Summary == "" {
		t.Errorf("root summary is empty")
	}
	if root.Usage == nil || root.Usage[0] != "vercel [options] [command | path]" {
		t.Errorf("root usage = %v, want the documented usage line", root.Usage)
	}
	scope := mustFlag(t, root, "scope")
	if !scope.Global || scope.Short != "S" {
		t.Errorf("root scope flag = %+v, want global with short S", scope)
	}
	mustFlag(t, root, "token")
	mustFlag(t, root, "cwd")
}

func TestDeployEntry(t *testing.T) {
	res := indexFixtures(t)
	deploy := mustFind(t, res, "vercel:deploy")
	if deploy.Summary == "" {
		t.Fatalf("deploy entry has an empty summary")
	}
	prod := mustFlag(t, deploy, "prod")
	if prod.Type != "bool" || prod.Description == "" {
		t.Errorf("prod flag = %+v, want a boolean with a description", prod)
	}
	project := mustFlag(t, deploy, "project")
	if project.Short != "p" || project.Type != "string" {
		t.Errorf("project flag = %+v, want short p and type string", project)
	}
	yes := mustFlag(t, deploy, "yes")
	if yes.Short != "y" {
		t.Errorf("yes flag short = %q, want y", yes.Short)
	}
	// Global options inherited from the root must be present.
	token := mustFlag(t, deploy, "token")
	if !token.Global {
		t.Errorf("token flag is not marked global on a child entry")
	}
	scope := mustFlag(t, deploy, "scope")
	if !scope.Global {
		t.Errorf("scope flag is not marked global on a child entry")
	}
	if len(deploy.Examples) == 0 {
		t.Errorf("deploy entry has no examples")
	}
	for _, ex := range deploy.Examples {
		if !strings.HasPrefix(ex.Command, "vercel") {
			t.Errorf("example command %q does not start with the binary name", ex.Command)
		}
	}
}

func TestDeployWaitArg(t *testing.T) {
	res := indexFixtures(t)
	wait := mustFind(t, res, "vercel:deploy:wait")
	if len(wait.Args) == 0 {
		t.Fatalf("deploy wait entry has no arguments")
	}
	found := false
	for _, a := range wait.Args {
		if a.Name == "deployment" {
			found = true
			if !a.Required {
				t.Errorf("deployment argument should be required")
			}
		}
	}
	if !found {
		t.Errorf("deploy wait arguments missing \"deployment\": %+v", wait.Args)
	}
}

func TestSandboxSubtree(t *testing.T) {
	res := indexFixtures(t)
	sandbox := mustFind(t, res, "vercel:sandbox")
	if sandbox.Summary == "" {
		t.Errorf("sandbox entry has an empty summary")
	}
	list := mustFind(t, res, "vercel:sandbox:list")
	if list.Summary != "List all sandboxes for the specified account and project." {
		t.Errorf("sandbox list summary = %q", list.Summary)
	}
	all := mustFlag(t, list, "all")
	if all.Short != "a" || all.Type != "bool" {
		t.Errorf("sandbox list all flag = %+v, want short a and type bool", all)
	}
	// Sandbox flags use the "- description" style with [optional] markers
	// stripped from the description text.
	if strings.Contains(all.Description, "[optional]") {
		t.Errorf("sandbox list all flag description keeps the optional marker: %q", all.Description)
	}
	snapshotsList := mustFind(t, res, "vercel:sandbox:snapshots:list")
	limit := mustFlag(t, snapshotsList, "limit")
	if limit.Type != "number" {
		t.Errorf("snapshots list limit flag type = %q, want number", limit.Type)
	}
}

func TestRiskHintsAndIntent(t *testing.T) {
	res := indexFixtures(t)
	remove := mustFind(t, res, "vercel:remove")
	if len(remove.RiskHints) == 0 || remove.RiskHints[0] != "destructive" {
		t.Errorf("remove risk hints = %v, want destructive", remove.RiskHints)
	}
	deploy := mustFind(t, res, "vercel:deploy")
	for _, keyword := range []string{"deploy", "publish"} {
		if !containsWord(deploy.Intent, keyword) {
			t.Errorf("deploy intent %q lacks %q", deploy.Intent, keyword)
		}
	}
	env := mustFind(t, res, "vercel:env")
	for _, keyword := range []string{"env", "environment", "variables"} {
		if !containsWord(env.Intent, keyword) {
			t.Errorf("env intent %q lacks %q", env.Intent, keyword)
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
