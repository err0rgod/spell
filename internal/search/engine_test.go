package search_test

import (
	"context"
	"reflect"
	"testing"

	"spell/internal/search"
	"spell/internal/testbook"
)

func TestIntentQueries(t *testing.T) {
	ctx := context.Background()
	store := testbook.BuildStore(t)
	eng := search.New(store.DB())

	cases := []struct {
		query string
		want  []string
	}{
		{"undo last commit", []string{"git:commit", "git:reset", "git:revert"}},
		{"deploy to cloudflare pages", []string{"cloudflare:pages:deploy"}},
		{"deploy to render", []string{"render:deploys:create", "render:deploys"}},
		{"list s3 buckets", []string{"awscli:s3api:list-buckets"}},
		{"terminate ec2 instances", []string{"awscli:ec2:terminate-instances"}},
		{"follow redirects", []string{"curl"}},
		{"get pods", []string{"kubectl:get"}},
		{"create pull request", []string{"gh:pr:create"}},
		{"show logs for pod", []string{"kubectl:logs"}},
		{"hard reset", []string{"git:reset"}},
		{"delete a service on render", []string{"render:services:delete"}},
		{"upload object to bucket", []string{"awscli:s3api:put-object"}},
		{"build docker image", []string{"docker:build"}},
		{"merge pull request", []string{"gh:pr:merge"}},
		{"plan infrastructure changes", []string{"terraform:plan"}},
	}
	for _, tc := range cases {
		hits, err := eng.Search(ctx, tc.query, search.Options{Limit: 5})
		if err != nil {
			t.Fatalf("Search(%q): %v", tc.query, err)
		}
		if len(hits) == 0 {
			t.Fatalf("Search(%q): no hits", tc.query)
		}
		top := hits[0].EntryID
		ok := false
		for _, w := range tc.want {
			if top == w {
				ok = true
				break
			}
		}
		if !ok {
			var got []string
			for _, h := range hits {
				got = append(got, h.EntryID)
			}
			t.Errorf("Search(%q) top = %s, want one of %v (hits: %v)", tc.query, top, tc.want, got)
		}
	}
}

func TestSearchDeterministicAndLimited(t *testing.T) {
	ctx := context.Background()
	store := testbook.BuildStore(t)
	eng := search.New(store.DB())
	a, err := eng.Search(ctx, "deploy", search.Options{Limit: 3})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(a) == 0 || len(a) > 3 {
		t.Fatalf("expected at most 3 hits, got %d", len(a))
	}
	b, err := eng.Search(ctx, "deploy", search.Options{Limit: 3})
	if err != nil {
		t.Fatalf("Search second call: %v", err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("search results are not deterministic:\n%+v\n%+v", a, b)
	}
	// A fresh engine must produce identical results.
	c, err := search.New(store.DB()).Search(ctx, "deploy", search.Options{Limit: 3})
	if err != nil {
		t.Fatalf("Search fresh engine: %v", err)
	}
	if !reflect.DeepEqual(a, c) {
		t.Fatalf("fresh engine results differ:\n%+v\n%+v", a, c)
	}
}

func TestToolFilter(t *testing.T) {
	ctx := context.Background()
	store := testbook.BuildStore(t)
	eng := search.New(store.DB())
	hits, err := eng.Search(ctx, "list", search.Options{Tool: "git", Limit: 20})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("expected git results")
	}
	for _, h := range hits {
		if h.Tool != "git" {
			t.Fatalf("tool filter leaked %s", h.Tool)
		}
	}
}

func TestTypoCorrection(t *testing.T) {
	ctx := context.Background()
	store := testbook.BuildStore(t)
	eng := search.New(store.DB())
	hits, err := eng.Search(ctx, "commti", search.Options{Limit: 5})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) == 0 || hits[0].EntryID != "git:commit" {
		t.Fatalf("expected typo correction to find git:commit, got %+v", hits)
	}
}

func TestEdgeQueries(t *testing.T) {
	ctx := context.Background()
	store := testbook.BuildStore(t)
	eng := search.New(store.DB())
	for _, q := range []string{"", "   ", "!!!", "deploy 'cloudflare' (pages) --project", "zzzzzzqqqq", "the of and"} {
		if _, err := eng.Search(ctx, q, search.Options{}); err != nil {
			t.Errorf("Search(%q) returned error: %v", q, err)
		}
	}
}
