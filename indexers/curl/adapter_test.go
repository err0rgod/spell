package curl

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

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
	if result.Tool.ID != "curl" || result.Tool.Name != "curl" {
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
	if len(result.Entries) != 1 {
		t.Fatalf("entry count = %d, want exactly 1 (curl has no subcommands)", len(result.Entries))
	}
	entry := result.Entries[0]
	if err := entry.Validate(); err != nil {
		t.Fatalf("entry %q: %v", entry.ID, err)
	}
	if entry.ID != "curl" {
		t.Fatalf("entry id = %q, want curl", entry.ID)
	}
	if len(entry.Path) != 0 {
		t.Fatalf("root entry path = %v, want empty", entry.Path)
	}
	if entry.Summary == "" {
		t.Fatal("entry has an empty summary")
	}
	if len(entry.Flags) < 200 {
		t.Fatalf("flag count = %d, want the full curl option list", len(entry.Flags))
	}
	assertASCII(t, "summary", entry.Summary)
	assertASCII(t, "explanation", entry.Explanation)
	for _, flag := range entry.Flags {
		assertASCII(t, "flag "+flag.Name, flag.Description)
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

func TestRepresentativeFlags(t *testing.T) {
	result := indexFixtures(t)
	entry := result.Entries[0]

	if entry.Summary != "Transfer data from or to a server" {
		t.Fatalf("summary = %q", entry.Summary)
	}
	for _, want := range []string{"http", "request", "download", "upload", "api", "rest", "json", "header", "auth", "proxy", "cookies", "ssl", "form"} {
		if !containsWord(entry.Intent, want) {
			t.Fatalf("intent %q missing %q", entry.Intent, want)
		}
	}
	if len(entry.RiskHints) != 0 {
		t.Fatalf("risk hints = %v, want none", entry.RiskHints)
	}

	data, ok := hasFlag(entry, "data")
	if !ok || data.Short != "d" {
		t.Fatalf("data flag wrong: %+v", data)
	}
	request, ok := hasFlag(entry, "request")
	if !ok || request.Short != "X" {
		t.Fatalf("request flag wrong: %+v", request)
	}
	if _, ok := hasFlag(entry, "url"); !ok {
		t.Fatal("curl entry is missing the url flag")
	}
	if _, ok := hasFlag(entry, "header"); !ok {
		t.Fatal("curl entry is missing the header flag")
	}
	if _, ok := hasFlag(entry, "cookie"); !ok {
		t.Fatal("curl entry is missing the cookie flag")
	}
	next, ok := hasFlag(entry, "next")
	if !ok || next.Short != ":" {
		t.Fatalf("next flag wrong: %+v", next)
	}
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

func TestParseFlagShapes(t *testing.T) {
	text := "curl 8.23.0 (Windows) libcurl/8.23.0\nRelease-Date: 2026-10-14\n\n" +
		"Usage: curl [options...] <url>\n" +
		" -d, --data <data>            Post data\n" +
		"     --rate <max request rate>  Request rate for serial transfers\n" +
		"     --fail                   Fail fast with no output on HTTP errors\n" +
		" -h, --help <subject>         Get help for commands\n" +
		" -:, --next                   Make next URL use separate options\n"
	d := parseHelp(text)
	if d.synopsis != "curl [options...] <url>" {
		t.Fatalf("synopsis = %q", d.synopsis)
	}
	if len(d.flags) != 5 {
		t.Fatalf("parsed %d flags, want 5", len(d.flags))
	}
	if d.flags[0].Name != "data" || d.flags[0].Short != "d" || d.flags[0].Type != "data" {
		t.Fatalf("data flag parsed wrong: %+v", d.flags[0])
	}
	if d.flags[1].Name != "rate" || d.flags[1].Type != "max request rate" {
		t.Fatalf("rate flag parsed wrong: %+v", d.flags[1])
	}
	if d.flags[2].Type != "bool" {
		t.Fatalf("fail flag type = %q, want bool", d.flags[2].Type)
	}
	if d.flags[3].Name != "help" || d.flags[3].Type != "subject" {
		t.Fatalf("help flag parsed wrong: %+v", d.flags[3])
	}
	if d.flags[4].Short != ":" {
		t.Fatalf("next flag short = %q, want :", d.flags[4].Short)
	}
	args := usageArgs(d.usage)
	if len(args) != 1 || args[0].Name != "url" || !args[0].Required {
		t.Fatalf("usage args = %+v", args)
	}
}

func TestParseContinuationAndHeading(t *testing.T) {
	text := "Usage: curl [options...] <url>\n" +
		" -d, --data <data>            Post data\n" +
		"                                   with an optional content type\n" +
		"http: HTTP and HTTPS protocol\n" +
		" -X, --request <method>       Specify request method to use\n"
	d := parseHelp(text)
	if len(d.flags) != 2 {
		t.Fatalf("parsed %d flags, want 2", len(d.flags))
	}
	if d.flags[0].Description != "Post data with an optional content type" {
		t.Fatalf("data description joined wrong: %q", d.flags[0].Description)
	}
	if d.flags[1].Name != "request" {
		t.Fatalf("category heading consumed a flag line: %+v", d.flags[1])
	}
}
