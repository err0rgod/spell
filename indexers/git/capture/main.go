// Command capture regenerates the git adapter fixtures from a locally
// installed git binary. It is the development helper for this adapter and
// mirrors the spellgen refresh flow:
//
//	go run ./indexers/git/capture                    # refresh indexers/git/fixtures
//	go run ./indexers/git/capture -bin C:\git\bin    # use a specific binary
//
// After refreshing, it runs Index once over the new fixtures and prints a
// summary so problems are visible immediately.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"spell/indexers/git"
	"spell/internal/spellbook"
)

func main() {
	out := flag.String("out", filepath.Join("indexers", "git", "fixtures"), "fixture directory to write")
	bin := flag.String("bin", "", "path to the git binary (defaults to SPELL_GIT_BIN or git)")
	flag.Parse()

	if *bin != "" {
		if err := os.Setenv("SPELL_GIT_BIN", *bin); err != nil {
			fail("set SPELL_GIT_BIN: %v", err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	adapter := git.New()
	refresher, ok := adapter.(spellbook.Refresher)
	if !ok {
		fail("git adapter does not implement spellbook.Refresher")
	}
	start := time.Now()
	if err := refresher.Refresh(ctx, *out, func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, format+"\n", args...)
	}); err != nil {
		fail("refresh: %v", err)
	}

	res, err := adapter.Index(ctx, *out)
	if err != nil {
		fail("index: %v", err)
	}
	flags := 0
	for _, e := range res.Entries {
		flags += len(e.Flags)
	}
	fmt.Printf("tool=%s version=%s entries=%d flags=%d fixtures=%s in %s\n",
		res.Tool.ID, res.Tool.Version, len(res.Entries), flags, *out, time.Since(start).Round(time.Millisecond))
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "capture: "+format+"\n", args...)
	os.Exit(1)
}
