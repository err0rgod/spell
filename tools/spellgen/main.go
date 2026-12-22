// Command spellgen builds or verifies per-tool spellbook packs, the pack
// manifest, and the embedded bootstrap packs.
//
// Usage:
//
//	go run ./tools/spellgen                 # rebuild all packs from fixtures
//	go run ./tools/spellgen -check          # verify committed packs are current
//	go run ./tools/spellgen -refresh        # recapture fixtures, then rebuild
//	go run ./tools/spellgen -only git,gh    # rebuild a subset while developing
//	go run ./tools/spellgen -bootstrap git,curl   # override embedded packs
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"spell/indexers/registry"
	"spell/internal/generate"
)

func splitList(s string) []string {
	var out []string
	for _, id := range strings.Split(s, ",") {
		if id = strings.TrimSpace(id); id != "" {
			out = append(out, id)
		}
	}
	return out
}

func main() {
	root := flag.String("root", ".", "repository root containing indexers/ and spellbookdata/")
	refresh := flag.Bool("refresh", false, "recapture fixtures from local binaries or pinned sources before indexing")
	check := flag.Bool("check", false, "verify that the committed packs match the fixtures instead of writing")
	only := flag.String("only", "", "comma-separated tool IDs to process")
	skip := flag.String("skip", "", "comma-separated tool IDs to exclude")
	bootstrap := flag.String("bootstrap", "", "comma-separated tool IDs embedded in the binary (default git,curl)")
	jsonOut := flag.Bool("json", false, "print the summary as JSON")
	quiet := flag.Bool("quiet", false, "suppress progress logs")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "spellgen builds or verifies per-tool spellbook packs.\n\nFlags:\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	opts := generate.Options{
		Root:      *root,
		Adapters:  registry.Adapters(),
		Refresh:   *refresh,
		Check:     *check,
		Only:      splitList(*only),
		Skip:      splitList(*skip),
		Bootstrap: splitList(*bootstrap),
	}
	if !*quiet {
		opts.Logf = func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, format+"\n", args...)
		}
	}
	start := time.Now()
	res, err := generate.Run(ctx, opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "spellgen:", err)
		os.Exit(1)
	}
	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			fmt.Fprintln(os.Stderr, "spellgen:", err)
			os.Exit(1)
		}
		return
	}
	mode := "built"
	if *check {
		mode = "verified"
	}
	fmt.Printf("%s %d packs, %d entries in %s\n", mode, len(res.Tools), res.Total, time.Since(start).Round(time.Millisecond))
	for _, t := range res.Tools {
		flagText := ""
		if t.Bootstrap {
			flagText = " bootstrap"
		}
		fmt.Printf("  %-12s %-18s entries=%-6d flags=%-6d args=%-5d pack=%-9d digest=%s%s\n",
			t.Tool, t.Version, t.Entries, t.Flags, t.Args, t.PackBytes, shortDigest(t.Digest), flagText)
	}
	fmt.Printf("manifest=%s packs_total=%d bytes\n", res.Manifest, res.PacksBytes)
}

func shortDigest(d string) string {
	if len(d) > 12 {
		return d[:12]
	}
	return d
}
