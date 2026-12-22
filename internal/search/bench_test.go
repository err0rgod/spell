package search_test

import (
	"context"
	"database/sql"
	"strconv"
	"testing"

	"spell/internal/search"
	"spell/internal/spellbook"
	"spell/internal/testbook"
)

// buildMultiPack builds one SQLite pack per tool in testbook and returns a
// search engine over every pack. It is shared by ranking tests and
// benchmarks.
func buildMultiPack(tb testing.TB) (*search.Engine, int) {
	tb.Helper()
	ctx := context.Background()
	results := testbook.Results()
	dbs := make([]*sql.DB, 0, len(results))
	for i, r := range results {
		prepared, err := spellbook.PrepareResults([]spellbook.Result{r})
		if err != nil {
			tb.Fatalf("PrepareResults: %v", err)
		}
		path := tb.TempDir() + "/pack-" + strconv.Itoa(i) + ".db"
		if _, err := spellbook.BuildDB(ctx, path, prepared); err != nil {
			tb.Fatalf("BuildDB: %v", err)
		}
		store, err := spellbook.Open(ctx, path)
		if err != nil {
			tb.Fatalf("Open: %v", err)
		}
		tb.Cleanup(func() { store.Close() })
		dbs = append(dbs, store.DB())
	}
	return search.NewMulti(dbs...), len(dbs)
}

func BenchmarkTypoCorrection(b *testing.B) {
	ctx := context.Background()
	eng, _ := buildMultiPack(b)
	// Warm up the vocabulary before measuring the correction pass.
	if _, err := eng.Search(ctx, "commti", search.Options{Limit: 5}); err != nil {
		b.Fatalf("warmup Search: %v", err)
	}
	for _, tc := range []struct {
		name  string
		query string
	}{
		{"typo", "commti"},
		{"nomatch", "zzzzqqqq xxyyzzww"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := eng.Search(ctx, tc.query, search.Options{Limit: 5}); err != nil {
					b.Fatalf("Search: %v", err)
				}
			}
		})
	}
}

func BenchmarkSearchMultiPack(b *testing.B) {
	ctx := context.Background()
	eng, _ := buildMultiPack(b)
	queries := []string{
		"get pods",
		"deploy to cloudflare pages",
		"undo last commit",
		"list s3 buckets",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, q := range queries {
			if _, err := eng.Search(ctx, q, search.Options{Limit: 10}); err != nil {
				b.Fatalf("Search(%q): %v", q, err)
			}
		}
	}
}
