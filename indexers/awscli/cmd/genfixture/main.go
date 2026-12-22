// Command genfixture regenerates the awscli pruned fixture from a local
// botocore data tree. It is a thin wrapper around the adapter Refresh logic
// so fixture maintenance does not require spellgen or the registry.
//
// Usage:
//
//	go run ./cmd/genfixture -fixtures ../../fixtures
//	go run ./cmd/genfixture -botocore <path-to-botocore-data>
//
// The botocore directory defaults to SPELL_BOTOCORE_DATA, then to the path
// recorded in the adapter.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"spell/indexers/awscli"
)

func main() {
	botocore := flag.String("botocore", "", "botocore data directory (default: SPELL_BOTOCORE_DATA or the adapter default)")
	fixtures := flag.String("fixtures", filepath.Join("..", "..", "fixtures"), "fixture output directory")
	timeout := flag.Duration("timeout", 10*time.Minute, "maximum time for the pruning run")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	if *botocore != "" {
		if err := os.Setenv("SPELL_BOTOCORE_DATA", *botocore); err != nil {
			fmt.Fprintln(os.Stderr, "genfixture:", err)
			os.Exit(1)
		}
	}
	start := time.Now()
	if err := awscli.New().(interface {
		Refresh(ctx context.Context, fixtureDir string, logf func(format string, args ...any)) error
	}).Refresh(ctx, *fixtures, func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, format+"\n", args...)
	}); err != nil {
		fmt.Fprintln(os.Stderr, "genfixture:", err)
		os.Exit(1)
	}
	fmt.Printf("awscli fixtures refreshed in %s\n", time.Since(start).Round(time.Millisecond))
}
