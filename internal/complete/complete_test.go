package complete_test

import (
	"context"
	"testing"
	"unicode/utf8"

	"spell/internal/complete"
	"spell/internal/spellbook"
	"spell/internal/testbook"
)

func suggest(t *testing.T, eng *complete.Engine, line string, cursor int) []complete.Suggestion {
	t.Helper()
	s, err := eng.Suggest(context.Background(), line, cursor)
	if err != nil {
		t.Fatalf("Suggest(%q, %d): %v", line, cursor, err)
	}
	return s
}

func find(s []complete.Suggestion, text string) *complete.Suggestion {
	for i := range s {
		if s[i].Text == text {
			return &s[i]
		}
	}
	return nil
}

func TestToolCompletion(t *testing.T) {
	store := testbook.BuildStore(t)
	eng := complete.New(store)

	all := suggest(t, eng, "", 0)
	if find(all, "git") == nil || find(all, "cloudflare") == nil {
		t.Fatalf("expected git and cloudflare in tool suggestions, got %+v", all)
	}
	if find(all, "cf") != nil {
		t.Fatalf("aliases should not duplicate canonical names for empty prefix")
	}

	s := suggest(t, eng, "cl", 2)
	c := find(s, "cloudflare")
	if c == nil || c.Append != "oudflare" || c.Kind != complete.KindTool || c.ReplaceStart != 0 || c.ReplaceEnd != 2 {
		t.Fatalf("unexpected cloudflare suggestion: %+v", s)
	}

	alias := suggest(t, eng, "cf", 2)
	a := find(alias, "cf")
	if a == nil || a.Kind != complete.KindTool || a.Display != "cf (cloudflare)" {
		t.Fatalf("expected cf alias suggestion, got %+v", alias)
	}
}

func TestSubcommandCompletion(t *testing.T) {
	store := testbook.BuildStore(t)
	eng := complete.New(store)

	s := suggest(t, eng, "git ", 4)
	c := find(s, "commit")
	if c == nil || c.Append != "commit" || c.Kind != complete.KindCommand || c.ReplaceStart != 4 || c.ReplaceEnd != 4 {
		t.Fatalf("unexpected git subcommands: %+v", s)
	}
	if find(s, "reset") == nil || find(s, "revert") == nil {
		t.Fatalf("expected reset and revert suggestions, got %+v", s)
	}

	s = suggest(t, eng, "git com", 7)
	c = find(s, "commit")
	if c == nil || c.Append != "mit" || c.ReplaceStart != 4 || c.ReplaceEnd != 7 {
		t.Fatalf("unexpected git com suggestion: %+v", s)
	}
	if find(s, "clean") != nil {
		t.Fatalf("clean should not match prefix com: %+v", s)
	}

	// Cursor in the middle of a token completes from the prefix up to cursor
	// and replaces the whole token.
	s = suggest(t, eng, "git commX", 8)
	c = find(s, "commit")
	if c == nil || c.Append != "it" || c.ReplaceEnd != 9 {
		t.Fatalf("unexpected mid-token suggestion: %+v", s)
	}

	// Alias resolves to the canonical tool.
	s = suggest(t, eng, "cf dns records ", 15)
	c = find(s, "list")
	if c == nil || c.Kind != complete.KindCommand {
		t.Fatalf("expected alias resolution to suggest list, got %+v", s)
	}

	if s := suggest(t, eng, "nosuchtool ", 11); len(s) != 0 {
		t.Fatalf("expected no suggestions for unknown tool, got %+v", s)
	}
	if s := suggest(t, eng, "git commit message", 18); len(s) != 0 {
		t.Fatalf("expected no suggestions for argument value, got %+v", s)
	}
}

func TestFlagCompletion(t *testing.T) {
	store := testbook.BuildStore(t)
	eng := complete.New(store)

	s := suggest(t, eng, "git commit --am", 15)
	f := find(s, "--amend")
	if f == nil || f.Append != "end" || f.Kind != complete.KindFlag || f.Description == "" || f.ReplaceStart != 11 || f.ReplaceEnd != 15 {
		t.Fatalf("unexpected amend suggestion: %+v", s)
	}

	s = suggest(t, eng, "git commit --", 13)
	for _, name := range []string{"--amend", "--message", "--all", "--no-verify"} {
		if find(s, name) == nil {
			t.Fatalf("expected %s in long flag suggestions, got %+v", name, s)
		}
	}
	if find(s, "--amend").Display != "--amend" {
		t.Fatalf("bool flag display should not include a type: %q", find(s, "--amend").Display)
	}
	if find(s, "--message").Display != "--message <string>" {
		t.Fatalf("value flag display should include type: %q", find(s, "--message").Display)
	}

	s = suggest(t, eng, "git commit -", 12)
	if find(s, "-m") == nil || find(s, "-a") == nil {
		t.Fatalf("expected short flags for bare dash, got %+v", s)
	}
	if s[0].Text != "-m" && s[0].Text != "-a" {
		t.Fatalf("short flags should come first for a bare dash, got %+v", s)
	}
	if find(s, "--amend") == nil {
		t.Fatalf("expected long flags after short flags for a bare dash, got %+v", s)
	}

	s = suggest(t, eng, "git commit -m", 13)
	if find(s, "-m") == nil {
		t.Fatalf("expected short flag -m, got %+v", s)
	}
	if find(s, "--message") != nil {
		t.Fatalf("typing -m should not suggest --message, got %+v", s)
	}

	// Single-dash long flags (terraform style).
	s = suggest(t, eng, "terraform plan -", 16)
	if find(s, "-var") == nil || find(s, "-auto-approve") == nil {
		t.Fatalf("expected single-dash long flags, got %+v", s)
	}
	if v := find(s, "-var"); v.Append != "var" || v.Display != "-var <string>" {
		t.Fatalf("unexpected -var suggestion: %+v", v)
	}

	// Root command with no subcommands suggests flags.
	s = suggest(t, eng, "curl --da", 9)
	if f := find(s, "--data"); f == nil || f.Append != "ta" || f.Kind != complete.KindFlag {
		t.Fatalf("expected --data suggestion for curl, got %+v", s)
	}

	// Global flags are available on subcommands.
	s = suggest(t, eng, "aws s3api put-object --re", 26)
	if f := find(s, "--region"); f == nil || f.Kind != complete.KindFlag {
		t.Fatalf("expected inherited global flag --region, got %+v", s)
	}
}

func TestCursorAtWhitespace(t *testing.T) {
	store := testbook.BuildStore(t)
	eng := complete.New(store)
	s := suggest(t, eng, "git ", 4)
	if len(s) == 0 {
		t.Fatal("expected suggestions at end of trailing space")
	}
	s = suggest(t, eng, "git", 3)
	if find(s, "git") == nil {
		t.Fatalf("expected exact tool suggestion for git, got %+v", s)
	}
}

// countingCatalog wraps a Catalog and counts Tools calls so tests can verify
// that empty tool lists are cached.
type countingCatalog struct {
	spellbook.Catalog
	toolsCalls int
	entriesFor map[string]int
}

func (c *countingCatalog) Tools(ctx context.Context) ([]spellbook.ToolInfo, error) {
	c.toolsCalls++
	return nil, nil
}

func (c *countingCatalog) CompletionEntries(ctx context.Context, toolID string) ([]spellbook.Entry, error) {
	if c.entriesFor == nil {
		c.entriesFor = make(map[string]int)
	}
	c.entriesFor[toolID]++
	return c.Catalog.CompletionEntries(ctx, toolID)
}

func TestEmptyToolListIsCached(t *testing.T) {
	cat := &countingCatalog{Catalog: testbook.BuildStore(t)}
	eng := complete.New(cat)
	for i := 0; i < 3; i++ {
		if s := suggest(t, eng, "git", 3); len(s) != 0 {
			t.Fatalf("expected no tool suggestions for empty catalog, got %+v", s)
		}
	}
	if cat.toolsCalls != 1 {
		t.Fatalf("empty tool list was not cached: Tools called %d times", cat.toolsCalls)
	}
}

// unicodeCatalog returns a tool whose name and subcommands contain non-ASCII
// letters that change UTF-8 byte length under case folding.
type unicodeCatalog struct {
	spellbook.Catalog
	tools   []spellbook.ToolInfo
	entries []spellbook.Entry
}

func (c *unicodeCatalog) Tools(ctx context.Context) ([]spellbook.ToolInfo, error) {
	return c.tools, nil
}

func (c *unicodeCatalog) Tool(ctx context.Context, idOrAlias string) (*spellbook.ToolInfo, error) {
	for i := range c.tools {
		if c.tools[i].ID == idOrAlias || c.tools[i].Name == idOrAlias {
			return &c.tools[i], nil
		}
	}
	return nil, spellbook.ErrNotFound
}

func (c *unicodeCatalog) CompletionEntries(ctx context.Context, toolID string) ([]spellbook.Entry, error) {
	return c.entries, nil
}

func TestUnicodeSuffixIsSafe(t *testing.T) {
	// U+0130 (Latin capital I with dot above) lowercases to two runes, "i"
	// plus a combining dot, so its lowercase form is longer in bytes than the
	// original. U+00C4 (A with diaeresis) lowercases to a single rune of the
	// same byte length. Both must produce a suffix that never splits a rune.
	cat := &unicodeCatalog{
		tools: []spellbook.ToolInfo{
			{ID: "İstanbul", Name: "İstanbul", Summary: "City CLI"},
			{ID: "Ärger", Name: "Ärger", Summary: "Trouble CLI"},
		},
		entries: []spellbook.Entry{
			{ID: "İstanbul:Über", Tool: "İstanbul", Path: []string{"Über"}, Summary: "Run Über"},
		},
	}
	eng := complete.New(cat)

	s := suggest(t, eng, "İs", len("İs"))
	got := find(s, "İstanbul")
	if got == nil {
		t.Fatalf("expected İstanbul suggestion, got %+v", s)
	}
	if got.Append != "tanbul" {
		t.Fatalf("unexpected suffix for İstanbul: %q", got.Append)
	}
	if !utf8.ValidString(got.Append) {
		t.Fatalf("suffix for İstanbul is not valid UTF-8: %q", got.Append)
	}

	// The prefix matches case-insensitively; the suffix is the remainder of
	// the original text after the matched bytes.
	s = suggest(t, eng, "ä", len("ä"))
	got = find(s, "Ärger")
	if got == nil {
		t.Fatalf("expected Ärger suggestion, got %+v", s)
	}
	if got.Append != "rger" {
		t.Fatalf("unexpected suffix for Ärger: %q", got.Append)
	}

	s = suggest(t, eng, "Ärger ü", len("Ärger ü"))
	cmd := find(s, "Über")
	if cmd == nil {
		t.Fatalf("expected Über subcommand, got %+v", s)
	}
	if cmd.Append != "ber" || !utf8.ValidString(cmd.Append) {
		t.Fatalf("unexpected suffix for Über: %q", cmd.Append)
	}
}

func TestFlagCompletionSkipsUsedAndAwaitingValue(t *testing.T) {
	store := testbook.BuildStore(t)
	eng := complete.New(store)

	// While typing the value of a value-taking flag, do not suggest flags.
	for _, line := range []string{"git commit -m ", "git commit --message ", "git commit -am ", "terraform plan -var "} {
		if s := suggest(t, eng, line, len(line)); len(s) != 0 {
			t.Fatalf("expected no suggestions while awaiting value for %q, got %+v", line, s)
		}
	}

	// Once a flag is used, a non-repeatable flag must not be suggested again.
	s := suggest(t, eng, "git commit -m hello ", len("git commit -m hello "))
	if find(s, "-m") != nil || find(s, "--message") != nil {
		t.Fatalf("used message flag still suggested: %+v", s)
	}
	if find(s, "--amend") == nil {
		t.Fatalf("expected unused --amend suggestion: %+v", s)
	}
	s = suggest(t, eng, "git commit --amend ", len("git commit --amend "))
	if find(s, "--amend") != nil {
		t.Fatalf("used --amend still suggested: %+v", s)
	}
	if find(s, "--message") == nil {
		t.Fatalf("expected unused --message suggestion: %+v", s)
	}
	s = suggest(t, eng, "git commit -mhello ", len("git commit -mhello "))
	if find(s, "-m") != nil || find(s, "--message") != nil {
		t.Fatalf("attached value did not mark -m used: %+v", s)
	}
	s = suggest(t, eng, "git commit -am hello ", len("git commit -am hello "))
	if find(s, "-a") != nil || find(s, "-m") != nil || find(s, "--message") != nil {
		t.Fatalf("short cluster did not mark -a and -m used: %+v", s)
	}

	// Repeatable flags stay available after use (terraform -var is repeatable).
	s = suggest(t, eng, "terraform plan -var x ", len("terraform plan -var x "))
	if find(s, "-var") == nil {
		t.Fatalf("repeatable -var should remain suggested: %+v", s)
	}
}
