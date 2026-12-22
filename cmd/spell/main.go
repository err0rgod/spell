// Command spell is the CLI entrypoint for Spell. It wires the embedded
// spellbook to the interactive TUI, deterministic search, the cast agent, and
// the guarded command runner.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"spell/internal/agent"
	"spell/internal/config"
	"spell/internal/display"
	"spell/internal/runner"
	"spell/internal/search"
	"spell/internal/spellbook"
	"spell/internal/tui"
	"spell/internal/web"
)

// usageLines is the help text printed for -h. Keep it ASCII-only.
const usageLines = `Spell: a command companion for terminal tools.

Usage:
  spell                      interactive mode with inline autocomplete
  spell "undo last commit"   deterministic search
  spell git commit --amend   command lookup (tool tokens are detected)
  spell cast "goal" [-r]     grounded agent: propose (and optionally run)
  spell web [--addr :7777]   embedded web app

Flags:
  -a, --cast     alias for cast
  -r, --run      run proposed commands after display and confirmation
      --yes      assume yes for non-destructive commands (destructive
                 commands still require --allow-destructive)
      --allow-destructive
                 allow destructive commands together with --yes
  -t, --tool ID  restrict search to one tool (id, name, or alias)
  -n, --limit N  number of search results (default 10)
      --json     print search results as JSON
  --addr ADDR    listen address for spell web (default 127.0.0.1:7777)
      --version  print version and exit
  -h, --help     print this help

Cast requires an API key in TOKENHARBOR_API_KEY or SPELL_LLM_API_KEY;
everything else works fully offline.
`

// version is the CLI version string.
const version = "1.0.0"

// exitCoder carries an exit status alongside an error.
type exitCoder struct {
	err  error
	code int
}

// Error implements error.
func (e *exitCoder) Error() string { return e.err.Error() }

// Unwrap supports errors.Is/As.
func (e *exitCoder) Unwrap() error { return e.err }

// castDisabledError marks a missing provider key so the CLI can exit with a
// distinct status code while remaining offline-friendly.
type castDisabledError struct{ err error }

// Error implements error.
func (e *castDisabledError) Error() string { return e.err.Error() }

// Unwrap supports errors.Is/As.
func (e *castDisabledError) Unwrap() error { return e.err }

func main() {
	if err := run(os.Args[1:]); err != nil {
		var ec *exitCoder
		if errors.As(err, &ec) {
			fmt.Fprintln(os.Stderr, "spell:", ec.err)
			os.Exit(ec.code)
		}
		var ce *castDisabledError
		if errors.As(err, &ce) {
			fmt.Fprintln(os.Stderr, "spell:", ce.err)
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "spell:", err)
		os.Exit(1)
	}
}

// cliConfig holds parsed command line flags.
type cliConfig struct {
	cast             bool
	run              bool
	yes              bool
	allowDestructive bool
	tool             string
	limit            int
	jsonOut          bool
	addr             string
	showVersion      bool
	helpFlag         bool
	helpRequested    bool
	rest             []string
}

// flagArity lists the registered flags and whether they take no value.
var flagArity = map[string]bool{
	"a": true, "cast": true, "r": true, "run": true,
	"yes": true, "allow-destructive": true,
	"t": false, "tool": false, "n": false, "limit": false,
	"json": true, "addr": false, "version": true,
	"h": true, "help": true,
}

// reservedWords are spell's own subcommands; flags after them are spell flags.
var reservedWords = map[string]bool{
	"web": true, "cast": true, "help": true, "version": true,
}

// splitFlags separates spell flag tokens from positional tokens. Go's flag
// package stops at the first positional, so Spell scans tokens itself:
//
//   - flags before any positional are always spell flags
//   - after a reserved word (web, cast, help, version) spell flags continue
//   - after a known tool token everything is passed through verbatim so
//     `spell git commit --amend` reaches the tool parser
//   - after a quoted multi-word query spell flags continue, so
//     `spell "undo last commit" -n 3` works
//
// Non-boolean flags consume one following value unless attached with "=".
// Unknown spell flags are dropped in tolerant mode and reported in strict
// mode; they never reach the flag set.
func splitFlags(args []string, knownTools map[string]bool, strict bool) (flags []string, positionals []string, err error) {
	passthrough := false
	i := 0
	for i < len(args) {
		tok := args[i]
		if tok == "--" && !passthrough {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if passthrough || !strings.HasPrefix(tok, "-") || tok == "-" {
			if !passthrough {
				switch {
				case reservedWords[tok]:
					// Stay in flag mode for spell's own subcommands.
				case knownTools[strings.ToLower(tok)]:
					passthrough = true
				}
			}
			positionals = append(positionals, tok)
			i++
			continue
		}
		name := strings.TrimLeft(tok, "-")
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			name = name[:eq]
		}
		if _, known := flagArity[name]; !known {
			if strict {
				return nil, nil, fmt.Errorf("invalid flag %s", tok)
			}
			// Tolerant mode drops unknown flags; a separate value token
			// would be misread as positional, but tolerant mode only runs
			// before the tool list is loaded and only for -h/--version.
			i++
			continue
		}
		flags = append(flags, tok)
		i++
		takesValue := false
		if arity, known := flagArity[name]; !known || !arity {
			takesValue = true
		}
		if takesValue && !strings.Contains(tok, "=") && i < len(args) {
			flags = append(flags, args[i])
			i++
		}
	}
	return flags, positionals, nil
}

// addFlagVars registers every spell flag on the flag set.
func addFlagVars(fs *flag.FlagSet, cfg *cliConfig) {
	fs.BoolVar(&cfg.cast, "a", false, "alias for cast")
	fs.BoolVar(&cfg.cast, "cast", false, "alias for cast")
	fs.BoolVar(&cfg.run, "r", false, "run proposed commands after confirmation")
	fs.BoolVar(&cfg.run, "run", false, "run proposed commands after confirmation")
	fs.BoolVar(&cfg.yes, "yes", false, "assume yes for non-destructive commands")
	fs.BoolVar(&cfg.allowDestructive, "allow-destructive", false, "allow destructive commands with --yes")
	fs.StringVar(&cfg.tool, "t", "", "restrict search to one tool")
	fs.StringVar(&cfg.tool, "tool", "", "restrict search to one tool")
	fs.IntVar(&cfg.limit, "n", 10, "number of search results")
	fs.IntVar(&cfg.limit, "limit", 10, "number of search results")
	fs.BoolVar(&cfg.jsonOut, "json", false, "print search results as JSON")
	fs.StringVar(&cfg.addr, "addr", "127.0.0.1:7777", "listen address for spell web")
	fs.BoolVar(&cfg.showVersion, "version", false, "print version")
	fs.BoolVar(&cfg.helpFlag, "h", false, "print help")
	fs.BoolVar(&cfg.helpFlag, "help", false, "print help")
}

// parseArgsStage splits and parses args in one pass. When knownTools is nil
// the pass is tolerant of unknown flags because tool-aware passthrough has
// not been applied yet; strict mode rejects unknown spell flags.
func parseArgsStage(args []string, knownTools map[string]bool, strict bool) (*cliConfig, error) {
	cfg := &cliConfig{}
	fs := flag.NewFlagSet("spell", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addFlagVars(fs, cfg)
	flagArgs, positionals, err := splitFlags(args, knownTools, strict)
	if err != nil {
		return nil, err
	}
	if err := fs.Parse(flagArgs); err != nil {
		return nil, fmt.Errorf("invalid flags: %w", err)
	}
	cfg.helpRequested = cfg.helpFlag
	cfg.rest = append(fs.Args(), positionals...)
	return cfg, nil
}

// parseArgs is the tool-unaware first pass used to detect -h and --version
// before the spellbook is opened.
func parseArgs(args []string) (*cliConfig, error) {
	return parseArgsStage(args, nil, false)
}

func run(args []string) error {
	cfg, err := parseArgs(args)
	if err != nil {
		return &exitCoder{err: err, code: 2}
	}
	if cfg.helpRequested {
		fmt.Print(usageLines)
		return nil
	}
	if cfg.showVersion || (len(args) == 1 && (args[0] == "version")) {
		fmt.Println("spell " + version)
		return nil
	}
	if len(args) == 0 || (len(args) == 1 && (args[0] == "-h" || args[0] == "--help")) {
		fmt.Print(usageLines)
		return nil
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store, err := spellbook.OpenEmbedded(ctx)
	if err != nil {
		return fmt.Errorf("open spellbook: %w", err)
	}
	defer store.Close()

	// Second pass with the tool list so flags after a tool name are passed
	// through to the tool instead of being parsed as spell flags.
	known, err := knownToolSet(ctx, store)
	if err != nil {
		return fmt.Errorf("load tools: %w", err)
	}
	cfg, err = parseArgsStage(args, known, true)
	if err != nil {
		return &exitCoder{err: err, code: 2}
	}
	if cfg.helpRequested {
		fmt.Print(usageLines)
		return nil
	}

	rest := cfg.rest
	switch {
	case cfg.cast:
		return runCast(ctx, store, rest, cfg)
	case len(rest) == 1 && rest[0] == "web":
		return runWeb(ctx, store, cfg.addr)
	case len(rest) == 0:
		return tui.Run(ctx, tui.Options{Store: store})
	case len(rest) == 1 && (rest[0] == "cast" || rest[0] == "help"):
		if rest[0] == "help" {
			fmt.Print(usageLines)
			return nil
		}
		return runCast(ctx, store, nil, cfg)
	default:
		return runLookup(ctx, store, rest, cfg)
	}
}

// knownToolSet builds the set of tool names, ids, and aliases for the
// tool-aware argument splitter.
func knownToolSet(ctx context.Context, store *spellbook.Store) (map[string]bool, error) {
	tools, err := store.Tools(ctx)
	if err != nil {
		return nil, err
	}
	known := make(map[string]bool, len(tools)*3)
	for _, t := range tools {
		known[strings.ToLower(t.ID)] = true
		if t.Name != "" {
			known[strings.ToLower(t.Name)] = true
		}
		for _, a := range t.Aliases {
			known[strings.ToLower(a)] = true
		}
	}
	return known, nil
}

func runWeb(ctx context.Context, store *spellbook.Store, addr string) error {
	server, err := web.New(web.Options{Store: store})
	if err != nil {
		return fmt.Errorf("start web: %w", err)
	}
	fmt.Printf("spell web listening on http://%s (Ctrl+C to stop)\n", addr)
	if err := server.ListenAndServe(ctx, addr); err != nil && ctx.Err() == nil {
		return fmt.Errorf("web server: %w", err)
	}
	return nil
}

func runLookup(ctx context.Context, store *spellbook.Store, args []string, cfg *cliConfig) error {
	eng := search.New(store.DB())
	tools, err := store.Tools(ctx)
	if err != nil {
		return fmt.Errorf("load tools: %w", err)
	}
	names := display.ToolNameMap(tools)

	// A leading token that resolves to a tool turns the rest into a command
	// path lookup with a search fallback.
	if len(args) > 1 {
		if tool, err := store.Tool(ctx, args[0]); err == nil {
			path := []string{}
			for _, tok := range args[1:] {
				if strings.HasPrefix(tok, "-") {
					break
				}
				path = append(path, tok)
			}
			entry, err := store.EntryByPath(ctx, tool.ID, path)
			if err == nil {
				if cfg.jsonOut {
					return printEntryJSON(entry)
				}
				printAnatomy(entry, tool)
				return nil
			}
			query := strings.Join(args[1:], " ")
			hits, err := eng.Search(ctx, query, search.Options{Tool: tool.ID, Limit: cfg.limit})
			if err != nil {
				return fmt.Errorf("search: %w", err)
			}
			return printHits(hits, names, cfg)
		}
	}
	query := strings.Join(args, " ")
	hits, err := eng.Search(ctx, query, search.Options{Tool: cfg.tool, Limit: cfg.limit})
	if err != nil {
		return fmt.Errorf("search: %w", err)
	}
	return printHits(hits, names, cfg)
}

func printAnatomy(entry *spellbook.Entry, tool *spellbook.ToolInfo) {
	for _, line := range display.AnatomyLines(entry, tool) {
		fmt.Println(line)
	}
}

func printEntryJSON(entry *spellbook.Entry) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(entry)
}

// hitJSON is the JSON shape for search results.
type hitJSON struct {
	EntryID string   `json:"entry_id"`
	Tool    string   `json:"tool"`
	Path    []string `json:"path,omitempty"`
	Summary string   `json:"summary"`
	Score   float64  `json:"score"`
}

func printHitsJSON(hits []search.Hit, names map[string]string) error {
	out := make([]hitJSON, 0, len(hits))
	for _, h := range hits {
		name := names[h.Tool]
		if name == "" {
			name = h.Tool
		}
		out = append(out, hitJSON{EntryID: h.EntryID, Tool: name, Path: h.Path, Summary: h.Summary, Score: h.Score})
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func printHits(hits []search.Hit, names map[string]string, cfg *cliConfig) error {
	if cfg.jsonOut {
		return printHitsJSON(hits, names)
	}
	if len(hits) == 0 {
		fmt.Println("No matching commands.")
		return nil
	}
	for i, h := range hits {
		name := names[h.Tool]
		if name == "" {
			name = h.Tool
		}
		cmd := name
		if len(h.Path) > 0 {
			cmd += " " + strings.Join(h.Path, " ")
		}
		fmt.Printf("%2d. %-24s %s\n", i+1, cmd, h.Summary)
	}
	return nil
}

func runCast(ctx context.Context, store *spellbook.Store, goalParts []string, cfg *cliConfig) error {
	goal := strings.TrimSpace(strings.Join(goalParts, " "))
	if goal == "" {
		return &exitCoder{err: errors.New(`cast requires a goal, for example spell cast "undo last commit"`), code: 2}
	}
	provider, configPath, err := config.Load()
	if err != nil {
		return err
	}
	if err := provider.Validate(configPath); err != nil {
		return &castDisabledError{err: err}
	}
	ag := agent.New(store, agent.NewClient(provider))
	result, err := ag.Propose(ctx, goal)
	if err != nil {
		return fmt.Errorf("cast: %w", err)
	}
	if result.Note != "" && len(result.Proposals) == 0 {
		fmt.Println(result.Note)
		return nil
	}

	fmt.Printf("Goal: %s\n\n", result.Goal)
	for i, p := range result.Proposals {
		fmt.Printf("[%d/%d] $ %s\n", i+1, len(result.Proposals), runner.FormatArgv(p.Argv))
		for _, line := range strings.Split(p.Explanation, "\n") {
			fmt.Printf("      %s\n", line)
		}
		if p.Destructive {
			fmt.Println("      warning: destructive command")
		}
		fmt.Printf("      source: %s\n", p.EntryID)
	}
	fmt.Printf("\nRetrieved %d spellbook entries; every command above is validated against them.\n", result.Retrieved)
	if !cfg.run {
		return nil
	}
	if hasPlaceholder(result) {
		return &exitCoder{err: errors.New("commands contain <placeholders>; fill in real values before running"), code: 2}
	}
	cmds := agent.ToRunnerCommands(result.Proposals)
	r := runner.New(runner.Options{Yes: cfg.yes, AllowDestructive: cfg.allowDestructive})
	if err := r.Run(ctx, cmds); err != nil {
		return fmt.Errorf("run: %w", err)
	}
	return nil
}

// hasPlaceholder reports whether any proposed command still contains an
// unfilled angle-bracket placeholder.
func hasPlaceholder(result agent.Result) bool {
	for _, p := range result.Proposals {
		if agent.HasPlaceholder(p.Argv) {
			return true
		}
	}
	return false
}
