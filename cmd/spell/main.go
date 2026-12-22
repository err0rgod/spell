// Command spell is the CLI entrypoint for Spell. It wires the installed and
// bootstrap spellbook packs to the interactive TUI, deterministic search, the
// cast agent, the guarded command runner, and pack management.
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

Tool packs:
  spell list                 list installed and available tools
  spell add <tool>...        install tool packs (git and curl are built in)
  spell remove <tool>...     remove installed tool packs
  spell update [tool...]     refresh installed packs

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
      --source URL  pack source for add/update (default: GitHub release assets,
                 override with SPELL_PACKS_URL)
  --addr ADDR    listen address for spell web (default 127.0.0.1:7777)
      --version  print version and exit
  -h, --help     print this help

Bootstrap packs (git and curl) are embedded in the binary. Run "spell add" to
download larger tool packs on demand. Cast requires an API key in
TOKENHARBOR_API_KEY or SPELL_LLM_API_KEY; everything else works offline.
`

// version is the CLI version string. It is a variable so release builds can
// override it with -ldflags "-X main.version=<tag>".
var version = "1.0.0"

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
		var sc *statusCoder
		if errors.As(err, &sc) {
			fmt.Fprintln(os.Stderr, "spell:", sc.msg)
			os.Exit(sc.code)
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
	source           string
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
	"json": true, "addr": false, "source": false, "version": true,
	"h": true, "help": true,
}

// reservedWords are spell's own subcommands; flags after them are spell flags.
var reservedWords = map[string]bool{
	"web": true, "cast": true, "help": true, "version": true,
	"list": true, "add": true, "remove": true, "rm": true, "update": true,
}

// splitFlags separates spell flag tokens from positional tokens. Go's flag
// package stops at the first positional, so Spell scans tokens itself:
//
//   - flags before any positional are always spell flags
//   - after a reserved word (web, cast, list, add, ...) spell flags continue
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
	fs.StringVar(&cfg.source, "source", "", "pack source for add and update")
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
// before packs are opened.
func parseArgs(args []string) (*cliConfig, error) {
	return parseArgsStage(args, nil, false)
}

func run(args []string) error {
	cfg, err := parseArgs(args)
	if err != nil {
		return &exitCoder{err: err, code: 2}
	}
	// Pack management commands are handled before help/version interception
	// so `spell add --help` and `spell list -h` print the pack usage.
	if handled, err := maybeRunPackCommand(context.Background(), args); handled {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Help and version are only intercepted before any positional token, so
	// `spell git commit --help` and `spell git -h` still pass through to the
	// command lookup below instead of printing Spell's own usage. A bare
	// `spell version` or `spell help` is always Spell's own subcommand.
	if len(args) == 1 && args[0] == "version" {
		fmt.Println("spell " + version)
		return nil
	}
	if len(args) == 1 && args[0] == "help" {
		fmt.Print(usageLines)
		return nil
	}
	if len(args) == 0 || !hasPositionalBeforeFlag(args, "h", "help") {
		if cfg.helpRequested || len(args) == 0 {
			fmt.Print(usageLines)
			return nil
		}
	}
	if !hasPositionalBeforeFlag(args, "version") {
		if cfg.showVersion {
			fmt.Println("spell " + version)
			return nil
		}
	}

	lib, err := spellbook.OpenDefault(ctx)
	if err != nil {
		return fmt.Errorf("open spellbook packs: %w", err)
	}
	defer lib.Close()

	// Second pass with the installed tool list so flags after a tool name
	// are passed through to the tool instead of parsed as spell flags.
	known, err := knownToolSet(ctx, lib)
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
		return runCast(ctx, lib, rest, cfg)
	case len(rest) > 0 && rest[0] == "cast":
		return runCast(ctx, lib, rest[1:], cfg)
	case len(rest) == 1 && rest[0] == "web":
		return runWeb(ctx, lib, cfg.addr)
	case len(rest) == 0:
		if len(lib.Stores()) == 0 {
			return errNoTool
		}
		return tui.Run(ctx, tui.Options{Store: spellbook.Catalog(lib)})
	case len(rest) == 1 && rest[0] == "help":
		fmt.Print(usageLines)
		return nil
	default:
		return runLookup(ctx, lib, rest, cfg)
	}
}

// hasPositionalBeforeFlag reports whether a positional token appears before
// any of the named flags in args. It lets help and version flags that follow
// a tool command be treated as tool arguments rather than Spell flags.
func hasPositionalBeforeFlag(args []string, names ...string) bool {
	isNamed := func(name string) bool {
		for _, n := range names {
			if name == n {
				return true
			}
		}
		return false
	}
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			return true
		}
		name := strings.TrimLeft(tok, "-")
		hasEq := strings.Contains(name, "=")
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			name = name[:eq]
		}
		if isNamed(name) {
			return false
		}
		if !hasEq {
			if arity, ok := flagArity[name]; ok && !arity && i+1 < len(args) {
				i++
			}
		}
	}
	return false
}

// packSubcommand returns the first positional token if it names a pack
// management subcommand. Flags that take a separate value are skipped along
// with their value so `spell --source DIR list` is recognized.
func packSubcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			return ""
		}
		if strings.HasPrefix(tok, "-") && tok != "-" {
			name := strings.TrimLeft(tok, "-")
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				continue
			}
			if arity, ok := flagArity[name]; ok && !arity && i+1 < len(args) {
				i++
			}
			continue
		}
		switch tok {
		case "list", "add", "remove", "rm", "update":
			return tok
		}
		return ""
	}
	return ""
}

// maybeRunPackCommand handles list/add/remove/update before the catalog is
// opened. Spell flags may appear before or after the subcommand; everything
// else after the subcommand is a tool name.
func maybeRunPackCommand(ctx context.Context, args []string) (bool, error) {
	sub := packSubcommand(args)
	if sub == "" {
		return false, nil
	}
	before := []string{}
	afterFlags := []string{}
	rest := []string{}
	seenSub := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !seenSub {
			if tok == sub {
				seenSub = true
				continue
			}
			if strings.HasPrefix(tok, "-") {
				before = append(before, tok)
				name := strings.TrimLeft(tok, "-")
				hasEq := strings.Contains(name, "=")
				if eq := strings.IndexByte(name, '='); eq >= 0 {
					name = name[:eq]
				}
				if !hasEq {
					if arity, ok := flagArity[name]; ok && !arity && i+1 < len(args) {
						i++
						before = append(before, args[i])
					}
				}
			}
			continue
		}
		if strings.HasPrefix(tok, "-") && tok != "-" {
			afterFlags = append(afterFlags, tok)
			name := strings.TrimLeft(tok, "-")
			hasEq := strings.Contains(name, "=")
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				name = name[:eq]
			}
			if !hasEq {
				if arity, ok := flagArity[name]; ok && !arity && i+1 < len(args) {
					i++
					afterFlags = append(afterFlags, args[i])
				}
			}
			continue
		}
		rest = append(rest, tok)
	}
	merged, err := parseArgsStage(append(append(before, afterFlags...), "__pack__"), nil, true)
	if err != nil {
		return true, &exitCoder{err: err, code: 2}
	}
	if merged.helpRequested {
		fmt.Print(packsUsage)
		return true, nil
	}
	source := merged.source
	if source == "" {
		source = strings.TrimSpace(os.Getenv("SPELL_PACKS_URL"))
	}
	return true, runPacks(ctx, sub, rest, source, merged.jsonOut)
}

// knownToolSet builds the set of installed tool names, ids, and aliases for
// the tool-aware argument splitter.
func knownToolSet(ctx context.Context, lib *spellbook.Library) (map[string]bool, error) {
	tools, err := lib.Tools(ctx)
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

func runWeb(ctx context.Context, lib *spellbook.Library, addr string) error {
	server, err := web.New(web.Options{Store: spellbook.Catalog(lib)})
	if err != nil {
		return fmt.Errorf("start web: %w", err)
	}
	err = server.ListenAndServe(ctx, addr, func(bound string) {
		fmt.Printf("spell web listening on http://%s (Ctrl+C to stop)\n", bound)
	})
	if err != nil && ctx.Err() == nil {
		return fmt.Errorf("web server: %w", err)
	}
	return nil
}

// printHitJSONForTests keeps the JSON encoding helper referenced when tests
// build the package without the CLI paths.
var _ = json.NewEncoder
