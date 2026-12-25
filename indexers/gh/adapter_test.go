package gh

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"spell/internal/helptext"
	"spell/internal/spellbook"
)

// indexFixtures runs Index once and fails the test on any error.
func indexFixtures(t *testing.T) spellbook.Result {
	t.Helper()
	result, err := New().Index(context.Background(), "fixtures")
	if err != nil {
		t.Fatalf("Index: %v", err)
	}
	if len(result.Entries) == 0 {
		t.Fatal("Index returned no entries")
	}
	return result
}

// findEntry returns the entry with the given space separated path.
func findEntry(t *testing.T, result spellbook.Result, path string) spellbook.Entry {
	t.Helper()
	for _, entry := range result.Entries {
		if entry.PathString() == path {
			return entry
		}
	}
	t.Fatalf("entry %q not found", path)
	return spellbook.Entry{}
}

// hasFlag reports whether the entry defines the named flag.
func hasFlag(entry spellbook.Entry, name string) (spellbook.Flag, bool) {
	for _, flag := range entry.Flags {
		if flag.Name == name {
			return flag, true
		}
	}
	return spellbook.Flag{}, false
}

// assertASCII fails the test when text contains non printable or non ASCII
// runes, which sanitized spellbook data must never contain.
func assertASCII(t *testing.T, what, text string) {
	t.Helper()
	for _, r := range text {
		if r > 127 || (r < 32 && r != '\n') {
			t.Fatalf("%s contains non ASCII rune %q in %q", what, r, text)
		}
	}
}

func TestIndexValidAndDeterministic(t *testing.T) {
	result := indexFixtures(t)
	if result.Tool.ID != "gh" || result.Tool.Name != "gh" {
		t.Fatalf("unexpected tool metadata: %+v", result.Tool)
	}
	if result.Tool.Version == "" {
		t.Fatal("tool version is empty")
	}
	if result.Tool.SourceKind != "help" {
		t.Fatalf("source kind = %q, want help", result.Tool.SourceKind)
	}
	if result.Tool.SourceRef == "" || result.Tool.AdapterVersion == "" || result.Tool.Summary == "" {
		t.Fatalf("incomplete tool metadata: %+v", result.Tool)
	}
	if len(result.Entries) < 50 {
		t.Fatalf("entry count = %d, want a full gh command tree", len(result.Entries))
	}
	ids := map[string]bool{}
	paths := map[string]bool{}
	totalFlags := 0
	for _, entry := range result.Entries {
		if err := entry.Validate(); err != nil {
			t.Fatalf("entry %q: %v", entry.ID, err)
		}
		if ids[entry.ID] {
			t.Fatalf("duplicate id %q", entry.ID)
		}
		ids[entry.ID] = true
		key := entry.PathString()
		if paths[key] {
			t.Fatalf("duplicate path %q", key)
		}
		paths[key] = true
		if entry.Summary == "" {
			t.Fatalf("entry %q has an empty summary", entry.ID)
		}
		if entry.Tool != "gh" {
			t.Fatalf("entry %q has tool %q", entry.ID, entry.Tool)
		}
		totalFlags += len(entry.Flags)
		assertASCII(t, "summary "+entry.ID, entry.Summary)
		assertASCII(t, "explanation "+entry.ID, entry.Explanation)
		for _, flag := range entry.Flags {
			assertASCII(t, "flag "+entry.ID+" "+flag.Name, flag.Description)
		}
	}
	if totalFlags < 100 {
		t.Fatalf("total flag count = %d, want a populated flag set", totalFlags)
	}
	again := indexFixtures(t)
	first, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	second, err := json.Marshal(again)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("Index output is not deterministic")
	}
}

func TestRepresentativeEntries(t *testing.T) {
	result := indexFixtures(t)

	root := findEntry(t, result, "")
	if root.Summary == "" || root.Synopsis == "" {
		t.Fatalf("root entry incomplete: %+v", root)
	}
	if _, ok := hasFlag(root, "help"); !ok {
		t.Fatal("root entry is missing the help flag")
	}

	create := findEntry(t, result, "pr create")
	if _, ok := hasFlag(create, "draft"); !ok {
		t.Fatal("gh pr create is missing the draft flag")
	}
	if flag, ok := hasFlag(create, "repo"); !ok || !flag.Global {
		t.Fatalf("gh pr create repo flag should be inherited and global, got %+v", flag)
	}

	merge := findEntry(t, result, "pr merge")
	for _, name := range []string{"squash", "delete-branch"} {
		if _, ok := hasFlag(merge, name); !ok {
			t.Fatalf("gh pr merge is missing the %s flag", name)
		}
	}

	if len(create.Examples) == 0 {
		t.Fatal("gh pr create has no examples")
	}

	login := findEntry(t, result, "auth login")
	if login.Summary == "" {
		t.Fatal("gh auth login has an empty summary")
	}
	if len(login.Flags) == 0 {
		t.Fatal("gh auth login has no flags")
	}
}

func TestIntentAndRiskHints(t *testing.T) {
	result := indexFixtures(t)

	deleted := findEntry(t, result, "alias delete")
	for _, want := range []string{"delete", "remove", "destroy"} {
		if !containsWord(deleted.Intent, want) {
			t.Fatalf("gh alias delete intent %q missing %q", deleted.Intent, want)
		}
	}
	if len(deleted.RiskHints) == 0 || deleted.RiskHints[0] != "destructive" {
		t.Fatalf("gh alias delete risk hints = %v, want destructive", deleted.RiskHints)
	}

	list := findEntry(t, result, "pr list")
	if !containsWord(list.Intent, "list") || !containsWord(list.Intent, "show") {
		t.Fatalf("gh pr list intent = %q, want list and show keywords", list.Intent)
	}
	if len(list.RiskHints) != 0 {
		t.Fatalf("gh pr list risk hints = %v, want none", list.RiskHints)
	}
}

// containsWord reports whether the space separated keyword string contains
// the given word.
func containsWord(s, word string) bool {
	for _, field := range bytes.Fields([]byte(s)) {
		if string(field) == word {
			return true
		}
	}
	return false
}

func TestSanitizeHelpPreservesASCIISymbols(t *testing.T) {
	in := "  $ gh api --method=POST <repo>`x`|y~^+\n" +
		"dash \u2014 ellipsis \u2026 emoji \U0001F600 tab\tsep\n" +
		"\x1b[31mcolor\x1b[0m\n\n\n\n  more "
	out := helptext.SanitizePreserveSymbols(in)
	for _, want := range []string{"$", "=", "<", ">", "`", "|", "~", "^", "+"} {
		if !strings.Contains(out, want) {
			t.Fatalf("sanitizeHelp dropped ASCII symbol %q from %q", want, out)
		}
	}
	if !strings.Contains(out, "dash -") {
		t.Fatalf("sanitizeHelp did not map em dash to hyphen: %q", out)
	}
	if strings.ContainsAny(out, "\u2014\u2026\u0001") || strings.Contains(out, "\U0001F600") {
		t.Fatalf("sanitizeHelp kept non ASCII noise: %q", out)
	}
	if strings.Contains(out, "\x1b") {
		t.Fatalf("sanitizeHelp kept escape sequences: %q", out)
	}
	if strings.Contains(out, "\t") {
		t.Fatalf("sanitizeHelp kept tabs: %q", out)
	}
	if again := helptext.SanitizePreserveSymbols(out); again != out {
		t.Fatalf("sanitizeHelp is not idempotent: %q vs %q", out, again)
	}
}

func TestParseFlagShapes(t *testing.T) {
	d := parseHelp("Work with things.\n\nUSAGE\n  gh thing <name> [flags]\n\nFLAGS\n  -s, --short string   A short flag\n" +
		"      --plain          A plain boolean\n      --toggle[=true|false]   A toggle boolean\n" +
		"  -p, --place PLACE    A placeholder flag (default \"here\")\n\nINHERITED FLAGS\n" +
		"      --help[=true|false]   Show help for command\n")
	if len(d.flags) != 5 {
		t.Fatalf("parsed %d flags, want 5", len(d.flags))
	}
	if d.flags[0].Name != "short" || d.flags[0].Short != "s" || d.flags[0].Type != "string" {
		t.Fatalf("short flag parsed wrong: %+v", d.flags[0])
	}
	if d.flags[0].Global {
		t.Fatal("FLAGS entries should not be marked global")
	}
	if d.flags[1].Type != "bool" {
		t.Fatalf("plain flag type = %q, want bool", d.flags[1].Type)
	}
	if d.flags[2].Type != "bool" {
		t.Fatalf("toggle flag type = %q, want bool", d.flags[2].Type)
	}
	if d.flags[3].Type != "PLACE" || d.flags[3].Default != "here" || d.flags[3].Global {
		t.Fatalf("placeholder flag parsed wrong: %+v", d.flags[3])
	}
	if d.flags[4].Name != "help" || !d.flags[4].Global {
		t.Fatalf("inherited flag parsed wrong: %+v", d.flags[4])
	}
}
