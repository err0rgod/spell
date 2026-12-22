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
	if one[0].EntryID != two[0].EntryID || one[0].Score != two[0].Score {
		t.Fatalf("multi-pack search changed the top hit: single=%+v multi=%+v", one[0], two[0])
	}
}
