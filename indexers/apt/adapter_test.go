package apt

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"spell/internal/spellbook"
)

func indexFixtures(t *testing.T) spellbook.Result {
	t.Helper()
	res, err := New().Index(context.Background(), "fixtures")
	if err != nil {
		t.Fatalf("Index: %v", err)
	}
	if len(res.Entries) == 0 {
		t.Fatal("Index returned no entries")
	}
	return res
}

func findEntry(t *testing.T, entries []spellbook.Entry, path ...string) spellbook.Entry {
	t.Helper()
	want := strings.Join(path, " ")
	for _, e := range entries {
		if strings.Join(e.Path, " ") == want {
			return e
		}
	}
	t.Fatalf("entry %q not found", want)
	return spellbook.Entry{}
}

func TestIndex(t *testing.T) {
	res := indexFixtures(t)
	if res.Tool.ID != "apt" || res.Tool.Name != "apt" {
		t.Fatalf("unexpected tool metadata: %+v", res.Tool)
	}
	if len(res.Tool.Aliases) != 1 || res.Tool.Aliases[0] != "apt-get" {
		t.Fatalf("tool aliases = %v, want [apt-get]", res.Tool.Aliases)
	}
	if res.Tool.Version != "2.8.4" {
		t.Fatalf("version = %q, want 2.8.4", res.Tool.Version)
	}
	if res.Tool.Summary == "" || res.Tool.SourceKind != "help" || res.Tool.SourceRef == "" || res.Tool.AdapterVersion == "" {
		t.Fatalf("incomplete tool metadata: %+v", res.Tool)
	}
	if len(res.Entries) != 28 {
		t.Fatalf("entry count = %d, want 28", len(res.Entries))
	}
	ids := make(map[string]bool, len(res.Entries))
	for _, e := range res.Entries {
		if err := e.Validate(); err != nil {
			t.Errorf("entry %s: validate: %v", e.ID, err)
		}
		if ids[e.ID] {
			t.Errorf("duplicate entry id %s", e.ID)
		}
		ids[e.ID] = true
		if e.Summary == "" || e.Explanation == "" {
			t.Errorf("entry %s has empty summary or explanation", e.ID)
		}
		for _, r := range e.Summary + e.Explanation + e.Intent {
			if r > 127 || (r < 32 && r != '\n') {
				t.Errorf("entry %s contains non-ASCII rune %q", e.ID, r)
			}
		}
	}

	root := findEntry(t, res.Entries)
	if len(root.Path) != 0 {
		t.Errorf("root path = %v, want empty", root.Path)
	}
	if root.Synopsis != "apt [options] command" {
		t.Errorf("root synopsis = %q", root.Synopsis)
	}
	if len(root.Usage) != 1 || root.Usage[0] != "apt [options] command" {
		t.Errorf("root usage = %v", root.Usage)
	}
	if !strings.Contains(root.Explanation, "package manager") {
		t.Errorf("root explanation = %q", root.Explanation)
	}

	update := findEntry(t, res.Entries, "update")
	if update.ID != "apt:update" {
		t.Errorf("update id = %q, want apt:update", update.ID)
	}
	if update.Summary != "update list of available packages" {
		t.Errorf("update summary = %q", update.Summary)
	}
	if len(update.Examples) != 1 || update.Examples[0].Command != "apt update" {
		t.Errorf("update examples = %+v", update.Examples)
	}
	if !strings.Contains(update.Intent, "upgrade") || !strings.Contains(update.Intent, "refresh") {
		t.Errorf("update intent = %q", update.Intent)
	}

	install := findEntry(t, res.Entries, "install")
	if install.Summary != "install packages" {
		t.Errorf("install summary = %q", install.Summary)
	}
	if len(install.Examples) != 1 || install.Examples[0].Command != "apt install nginx" {
		t.Errorf("install examples = %+v", install.Examples)
	}

	purge := findEntry(t, res.Entries, "purge")
	if purge.Summary == "" || len(purge.Examples) != 1 || purge.Examples[0].Command != "apt purge nginx" {
		t.Errorf("purge entry incomplete: %+v", purge)
	}
	if len(purge.RiskHints) != 1 || purge.RiskHints[0] != "destructive" {
		t.Errorf("purge risk hints = %v, want destructive", purge.RiskHints)
	}
	if len(install.RiskHints) != 0 {
		t.Errorf("install risk hints = %v, want none", install.RiskHints)
	}

	for _, cmd := range []string{"list", "search", "show", "remove", "autoremove", "upgrade", "full-upgrade", "edit-sources", "satisfy", "policy", "depends", "rdepends", "showsrc", "clean", "autoclean", "source", "download", "changelog", "build-dep"} {
		e := findEntry(t, res.Entries, cmd)
		if e.Summary == "" {
			t.Errorf("%s has empty summary", cmd)
		}
	}
}

func TestDeterministic(t *testing.T) {
	first, err := json.Marshal(indexFixtures(t))
	if err != nil {
		t.Fatal(err)
	}
	second, err := json.Marshal(indexFixtures(t))
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Fatal("Index output is not deterministic")
	}
}

func TestParseRootHelpAndCommandList(t *testing.T) {
	text := "apt 9.9 (test)\n" +
		"Usage: apt [options] command\n\n" +
		"apt is a package manager.\n\n" +
		"Most used commands:\n" +
		"  update - update package lists\n" +
		"  install - install packages\n\n" +
		"See apt(8) for more information.\n"
	synopsis, usage, explanation := parseRootHelp(text)
	if synopsis != "apt [options] command" || len(usage) != 1 {
		t.Fatalf("synopsis=%q usage=%v", synopsis, usage)
	}
	if explanation != "apt is a package manager." {
		t.Fatalf("explanation=%q", explanation)
	}
	cmds := parseCommandList(text)
	if len(cmds) != 2 || cmds[0].name != "update" || cmds[1].summary != "install packages" {
		t.Fatalf("commands = %+v", cmds)
	}
}

func TestID(t *testing.T) {
	if got := New().ID(); got != "apt" {
		t.Errorf("ID() = %q, want apt", got)
	}
}
