package cloudflare

import (
	"context"
	"os"
	"testing"
	"time"

	"spell/internal/spellbook"
)

// TestRefreshLive regenerates the committed fixtures from a locally installed
// cf binary. It executes the local CLI many times and takes several minutes,
// so it is skipped unless SPELL_REFRESH_FIXTURES is set:
//
//	SPELL_REFRESH_FIXTURES=1 go test -timeout 30m -run TestRefreshLive ./indexers/cloudflare
func TestRefreshLive(t *testing.T) {
	if os.Getenv("SPELL_REFRESH_FIXTURES") == "" {
		t.Skip("set SPELL_REFRESH_FIXTURES=1 to regenerate fixtures from the local binary")
	}
	ad := New()
	r, ok := ad.(spellbook.Refresher)
	if !ok {
		t.Fatal("adapter does not implement spellbook.Refresher")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	if err := r.Refresh(ctx, "fixtures", t.Logf); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	res, err := ad.Index(ctx, "fixtures")
	if err != nil {
		t.Fatalf("Index after Refresh: %v", err)
	}
	if len(res.Entries) == 0 {
		t.Fatal("Index returned no entries after Refresh")
	}
	t.Logf("refreshed fixtures: %d entries", len(res.Entries))
}
