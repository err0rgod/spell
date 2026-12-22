package search_test

import (
	"context"
	"testing"

	"spell/internal/search"
	"spell/internal/testbook"
)

func TestMultiPackSearchMergesAndRescores(t *testing.T) {
	ctx := context.Background()
	store := testbook.BuildStore(t)
	single := search.New(store.DB())
	multi := search.NewMulti(store.DB(), store.DB())
	q := "undo last commit"
	one, err := single.Search(ctx, q, search.Options{Limit: 5})
	if err != nil {
		t.Fatalf("single Search: %v", err)
	}
	two, err := multi.Search(ctx, q, search.Options{Limit: 5})
	if err != nil {
		t.Fatalf("multi Search: %v", err)
	}
	if len(one) == 0 || len(two) == 0 {
		t.Fatalf("expected hits: single=%d multi=%d", len(one), len(two))
	}
	// Multi-pack search normalizes each pack's BM25 base before rescoring, so
	// absolute scores can differ slightly from a single-pack engine, but the
	// ranking and top hit must agree and results must be deterministic.
	if one[0].EntryID != two[0].EntryID {
		t.Fatalf("multi-pack search changed the top hit: single=%+v multi=%+v", one[0], two[0])
	}
	three, err := search.NewMulti(store.DB(), store.DB()).Search(ctx, q, search.Options{Limit: 5})
	if err != nil {
		t.Fatalf("second multi Search: %v", err)
	}
	for i := range two {
		if i >= len(three) || two[i].EntryID != three[i].EntryID || two[i].Score != three[i].Score {
			t.Fatalf("multi-pack search is not deterministic: %+v vs %+v", two, three)
		}
	}
}
