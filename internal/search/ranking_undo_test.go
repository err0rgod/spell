package search_test

import (
	"context"
	"reflect"
	"testing"

	"spell/internal/search"
	"spell/internal/spellbook"
	"spell/internal/testbook"
)

// undoDecoyResult returns a pack with an entry that mirrors a real-world trap
// observed with installed packs: its path literally ends in "undo" and its
// summary mentions "the last ...", so it matches two of the three query words
// for "undo last commit" without having anything to do with commits. The pack
// is built alongside testbook so the git entries compete against it.
func undoDecoyResult() spellbook.Result {
	return spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID: "railway", Name: "railway", Summary: "Interact with Railway via CLI", Version: "1.0.0",
			SourceKind: "help", SourceRef: "fixture:railway", AdapterVersion: "1",
		},
		Entries: []spellbook.Entry{
			{
				ID:      "railway:config:migrate:undo",
				Tool:    "railway",
				Path:    []string{"config", "migrate", "undo"},
				Summary: "Restore paths saved by the last cutover",
				Intent:  "config migrate undo",
			},
		},
	}
}

// undoResults returns testbook results plus the undo decoy pack.
func undoResults() []spellbook.Result {
	results := testbook.Results()
	return append(results, undoDecoyResult())
}

// TestUndoLastCommitBeatsLiteralUndoPath checks that a command whose path
// matches the action word "undo" literally cannot outrank git commit, which
// matches the content noun "commit" in its path and the action "undo" through
// its curated intent synonyms (amend). This is the regression test for the
// railway config migrate undo mis-ranking seen with installed packs.
func TestUndoLastCommitBeatsLiteralUndoPath(t *testing.T) {
	ctx := context.Background()
	eng, _ := buildPacks(t, undoResults())

	hits, err := eng.Search(ctx, "undo last commit", search.Options{Limit: 10})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("expected hits")
	}
	rank := make(map[string]int, len(hits))
	for i, h := range hits {
		rank[h.EntryID] = i + 1
	}
	commitRank, ok := rank["git:commit"]
	if !ok {
		t.Fatalf("git:commit missing from hits: %v", topIDs(hits, 5))
	}
	decoyRank, ok := rank["railway:config:migrate:undo"]
	if ok && decoyRank <= commitRank {
		t.Fatalf("decoy ranked %d ahead of git:commit at %d (top 5: %v)", decoyRank, commitRank, topIDs(hits, 5))
	}
	if commitRank > 3 {
		t.Fatalf("git:commit ranked %d, want top 3 (top 5: %v)", commitRank, topIDs(hits, 5))
	}
}

// TestUndoLastCommitTopThree checks that all three plausible undo-commit
// commands (commit via amend, reset, revert) occupy the top three places.
func TestUndoLastCommitTopThree(t *testing.T) {
	ctx := context.Background()
	eng, _ := buildPacks(t, undoResults())

	hits, err := eng.Search(ctx, "undo last commit", search.Options{Limit: 3})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) < 3 {
		t.Fatalf("expected at least 3 hits, got %d", len(hits))
	}
	got := map[string]bool{}
	for _, h := range hits {
		got[h.EntryID] = true
	}
	for _, want := range []string{"git:commit", "git:reset", "git:revert"} {
		if !got[want] {
			t.Errorf("top 3 %v is missing %s", topIDs(hits, 3), want)
		}
	}
}

// TestUndoRankingDeterministic checks that the undo query ranking is stable
// across repeated searches on the same engine and on a fresh engine.
func TestUndoRankingDeterministic(t *testing.T) {
	ctx := context.Background()
	results := undoResults()
	eng, _ := buildPacks(t, results)
	first, err := eng.Search(ctx, "undo last commit", search.Options{Limit: 5})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	second, err := eng.Search(ctx, "undo last commit", search.Options{Limit: 5})
	if err != nil {
		t.Fatalf("second Search: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("Search is not deterministic:\n first: %+v\nsecond: %+v", first, second)
	}
	fresh, _ := buildPacks(t, undoResults())
	third, err := fresh.Search(ctx, "undo last commit", search.Options{Limit: 5})
	if err != nil {
		t.Fatalf("fresh Search: %v", err)
	}
	if !reflect.DeepEqual(first, third) {
		t.Fatalf("fresh engine ranking differs:\n first: %+v\n fresh: %+v", first, third)
	}
}
