package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"spell/internal/search"
)

func TestPrintHitsShowsExampleForTopHit(t *testing.T) {
	var buf bytes.Buffer
	hits := []search.Hit{
		{EntryID: "git:reset", Tool: "git", Path: []string{"reset"}, Summary: "Reset current HEAD", Example: "git reset --soft HEAD~1"},
		{EntryID: "git:revert", Tool: "git", Path: []string{"revert"}, Summary: "Revert commits", Example: "git revert HEAD"},
	}
	if err := printHits(&buf, hits, map[string]string{"git": "git"}, &cliConfig{}); err != nil {
		t.Fatalf("printHits: %v", err)
	}
	out := buf.String()
	for _, want := range []string{"Example: git reset --soft HEAD~1", "Example: git revert HEAD"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

func TestPrintHitsNoMatchSuggestsCast(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	if err := runLookup(context.Background(), lib, []string{"kill a process on port 3000"}, &cliConfig{}, &buf); err != nil {
		t.Fatalf("runLookup: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "No matching commands") || !strings.Contains(out, "spell cast") {
		t.Fatalf("no-match output should suggest cast:\n%s", out)
	}
}

func TestSearchJSONIncludesExample(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	cfg := &cliConfig{jsonOut: true, limit: 5}
	if err := runLookup(context.Background(), lib, []string{"edit commit message"}, cfg, &buf); err != nil {
		t.Fatalf("runLookup: %v", err)
	}
	var hits []hitJSON
	decodeJSON(t, buf.Bytes(), &hits)
	if len(hits) == 0 || hits[0].EntryID != "git:commit" {
		t.Fatalf("unexpected hits: %+v", hits)
	}
	if hits[0].Example != "git commit --amend" {
		t.Fatalf("example = %q, want git commit --amend", hits[0].Example)
	}
}
