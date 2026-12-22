package search_test

import (
	"context"
	"testing"

	"spell/internal/search"
	"spell/internal/spellbook"
	"spell/internal/testbook"
)

func TestMultiPackRankingPrefersDirectTool(t *testing.T) {
	ctx := context.Background()
	// Two separate packs, as if installed independently.
	results := testbook.Results()
	var first, second []spellbook.Result
	for _, r := range results {
		switch r.Tool.ID {
		case "git", "curl":
			first = append(first, r)
		default:
			second = append(second, r)
		}
	}
	prepare := func(rs []spellbook.Result) *spellbook.Store {
		t.Helper()
		prepared, err := spellbook.PrepareResults(rs)
		if err != nil {
			t.Fatalf("PrepareResults: %v", err)
		}
		path := t.TempDir() + "/pack.db"
		if _, err := spellbook.BuildDB(ctx, path, prepared); err != nil {
			t.Fatalf("BuildDB: %v", err)
		}
		store, err := spellbook.Open(ctx, path)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		t.Cleanup(func() { store.Close() })
		return store
	}
	a := prepare(first)
	b := prepare(second)
	eng := search.NewMulti(a.DB(), b.DB())

	cases := []struct {
		query string
		want  []string
	}{
		{"undo last commit", []string{"git:commit", "git:reset", "git:revert"}},
		{"create pull request", []string{"gh:pr:create"}},
		{"deploy to cloudflare pages", []string{"cloudflare:pages:deploy"}},
		{"terminate ec2 instances", []string{"awscli:ec2:terminate-instances"}},
		{"get pods", []string{"kubectl:get"}},
	}
	for _, tc := range cases {
		hits, err := eng.Search(ctx, tc.query, search.Options{Limit: 5})
		if err != nil {
			t.Fatalf("Search(%q): %v", tc.query, err)
		}
		if len(hits) == 0 {
			t.Fatalf("Search(%q): no hits", tc.query)
		}
		ok := false
		for _, w := range tc.want {
			if hits[0].EntryID == w {
				ok = true
			}
		}
		if !ok {
			t.Errorf("Search(%q) top = %s, want one of %v", tc.query, hits[0].EntryID, tc.want)
		}
	}

	// A tool filter must restrict results to that pack's tool.
	hits, err := eng.Search(ctx, "list", search.Options{Tool: "gh", Limit: 10})
	if err != nil {
		t.Fatalf("filtered Search: %v", err)
	}
	for _, h := range hits {
		if h.Tool != "gh" {
			t.Fatalf("tool filter leaked %s", h.Tool)
		}
	}
}
