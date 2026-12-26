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
)

// usageLines is the help text printed for -h. Keep it ASCII-only.
const usageLines = `Spell: a command companion for terminal tools.

Usage:
  spell                      interactive mode with inline autocomplete
  spell "undo last commit"   deterministic search
  spell git commit --amend   command lookup (tool tokens are detected)
  spell tool <tool>          tool overview: groups and commands
  spell complete --line L --cursor N
                             token-aware command-line completion
  spell complete --line L --cursor N --plain
                             completion candidates, one per line, for shells
  spell complete --serve     serve completion requests on stdin as JSON lines
                             for editor and shell predictor integrations
  spell completion <shell>   print a completion script: bash, zsh, fish,
                             or powershell (alias pwsh)
  spell quiet [on|off]       only show live shell suggestions for spell lines
  spell cast "goal" [-r]     grounded agent: propose (and optionally run)

Tool packs:
  spell list                 list installed and available tools
  spell add <tool>...        install tool packs (git and curl are built in)
  spell remove <tool>...     remove installed tool packs
  spell update               update Spell and all installed packs
  spell update --upgrade [--to TAG]
                             upgrade Spell to latest or a newer target, then
                             refresh installed packs
  spell update --downgrade --to TAG
                             downgrade Spell to an older target, then refresh
                             installed packs
  spell update [tool...]     update Spell and refresh only listed packs
  (a local --source directory skips the Spell binary update)

Flags:
  -a, --cast     alias for cast
  -r, --run      run proposed commands after display and confirmation
      --yes      assume yes for non-destructive commands (destructive
                 commands still require --allow-destructive)
      --allow-destructive
                 allow destructive commands together with --yes
  -t, --tool ID  restrict search to one tool (id, name, or alias)
  -n, --limit N  number of search results (default 10)
      --json     print machine-readable JSON (list, search, lookup, tool,
                 complete, cast); cannot be combined with --run for cast
      --line L   command line to complete (for complete)
      --cursor N byte cursor offset into --line (default: end of line)
      --plain    print one completion candidate per line (for shell
                 completion scripts; cannot be combined with --json)
      --serve    serve completion requests on stdin as newline-delimited
                 JSON for editor and shell predictor integrations
      --source URL  pack and release source for add/update (default: GitHub
                 release assets, override with SPELL_PACKS_URL)
      --upgrade  with update: allow only a newer Spell release
      --downgrade
                 with update: install an older Spell release (requires --to)
      --to TAG   with update: target release tag, for example v1.8.0
      --version  print version and exit
  -h, --help     print this help

"tool" and "complete" are reserved spell subcommands. "spell tool <tool>" is
treated as the tool overview only when <tool> resolves to an installed tool
id, name, or alias; otherwise the line is handled as a normal lookup or
search. A tool with the literal id "tool" or "complete" cannot be addressed
directly as a command; filter search with -t instead. "completion" is also
reserved: "spell completion <shell>" prints a shell completion script.

For lookups, a trailing --json after the command path (spell gh pr create
--json) is accepted as a spell flag. With --json, exact lookups print one
entry object, searches print an array of hits, and errors print {"error": ...}.

Bootstrap packs (git and curl) are embedded in the binary. Run "spell add" to
download larger tool packs on demand. Cast uses the hosted cast server at
https://spell.nirbhay.me by default (POST /api/cast), so no provider key is
needed. Set SPELL_CAST_SERVER_URL and optional SPELL_CAST_TOKEN for another
server, or SPELL_CAST_MODE=direct with TOKENHARBOR_API_KEY or SPELL_LLM_API_KEY
to call a provider directly. Everything else works offline.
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

// silentError carries an exit status for an error that was already reported
// on stdout as JSON. main exits without printing anything to stderr.
type silentError struct{ code int }

// Error implements error.
func (e *silentError) Error() string { return "spell: error already reported" }

func main() {
	if err := run(os.Args[1:]); err != nil {
		var se *silentError
		if errors.As(err, &se) {
			os.Exit(se.code)
		}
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
	plainOut         bool
	serve            bool
	source           string
	upgrade          bool
	downgrade        bool
	toVersion        string
	line             string
	lineProvided     bool
	cursor           int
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
	"json": true, "plain": true, "serve": true, "source": false, "line": false, "cursor": false,
	"upgrade": true, "downgrade": true, "to": false,
	"version": true, "h": true, "help": true,
}

// reservedWords are spell's own subcommands; flags after them are spell flags.
// "tool", "complete", and "completion" are reserved: a tool whose
// id/name/alias equals one of those words cannot be invoked as a command by
// that word, but remains searchable with -t. "spell tool <tool>" is only
// treated as the tool overview when <tool> resolves to an installed tool.
var reservedWords = map[string]bool{
	"cast": true, "help": true, "version": true,
	"list": true, "add": true, "remove": true, "rm": true, "update": true,
	"tool": true, "complete": true, "completion": true, "quiet": true,
}

// splitFlags separates spell flag tokens from positional tokens. Go's flag
// package stops at the first positional, so Spell scans tokens itself:
//
//   - flags before any positional are always spell flags
//   - after a reserved word (cast, list, add, ...) spell flags continue
//   - after a known tool token everything is passed through verbatim so
//     `spell git commit --amend` reaches the tool parser
//   - a tool token after the reserved "tool", "complete", or "completion"
//     subcommand is an argument to that subcommand, not a tool invocation, so
//     flags stay spell flags: `spell tool gh --json` and
//     `spell complete --line ...` work
//   - after a quoted multi-word query spell flags continue, so
//     `spell "undo last commit" -n 3` works
//
// Non-boolean flags consume one following value unless attached with "=".
// Unknown spell flags are dropped in tolerant mode and reported in strict
// mode; they never reach the flag set.
func splitFlags(args []string, knownTools map[string]bool, strict bool) (flags []string, positionals []string, err error) {
	passthrough := false
	firstPositional := ""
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
				case knownTools[strings.ToLower(tok)] && firstPositional != "tool" && firstPositional != "complete" && firstPositional != "completion":
					passthrough = true
				}
				if firstPositional == "" {
					firstPositional = tok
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
	fs.BoolVar(&cfg.jsonOut, "json", false, "print machine-readable JSON output")
	fs.BoolVar(&cfg.plainOut, "plain", false, "print one completion candidate per line")
	fs.BoolVar(&cfg.serve, "serve", false, "serve completion requests on stdin as newline-delimited JSON")
	fs.StringVar(&cfg.source, "source", "", "pack and release source for add and update")
	fs.BoolVar(&cfg.upgrade, "upgrade", false, "update Spell to a newer release")
	fs.BoolVar(&cfg.downgrade, "downgrade", false, "update Spell to an older release")
	fs.StringVar(&cfg.toVersion, "to", "", "target release tag for update")
	fs.StringVar(&cfg.line, "line", "", "command line to complete (complete subcommand)")
	fs.IntVar(&cfg.cursor, "cursor", -1, "byte cursor offset into --line (complete subcommand)")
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
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "line" {
			cfg.lineProvided = true
		}
	})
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
	// Pack management and completion script commands are handled before
	// help/version interception so `spell add --help` and `spell list -h`
	// print the pack usage and `spell completion --help` prints the
	// completion usage. Both work without opening the spellbook.
	if handled, err := maybeRunPackCommand(context.Background(), args); handled {
		return err
	}
	if handled, err := maybeRunQuietCommand(args, os.Stdout); handled {
		return err
	}
	if handled, err := maybeRunCompletionCommand(args, os.Stdout); handled {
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
		return runCast(ctx, lib, rest, cfg, os.Stdout)
	case len(rest) > 0 && rest[0] == "cast":
		return runCast(ctx, lib, rest[1:], cfg, os.Stdout)
	case len(rest) > 0 && rest[0] == "complete":
		if cfg.serve {
			return runCompleteServe(ctx, lib, os.Stdin, os.Stdout)
		}
		return runComplete(ctx, lib, cfg, os.Stdout)
	case len(rest) > 0 && rest[0] == "tool":
		if handled, err := maybeRunToolCommand(ctx, lib, rest, cfg, os.Stdout); handled {
			return err
		}
		return runLookup(ctx, lib, rest, cfg, os.Stdout)
	case len(rest) == 0:
		if len(lib.Stores()) == 0 {
			return errNoTool
		}
		return tui.Run(ctx, tui.Options{Store: spellbook.Catalog(lib)})
	case len(rest) == 1 && rest[0] == "help":
		fmt.Print(usageLines)
		return nil
	default:
		return runLookup(ctx, lib, rest, cfg, os.Stdout)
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
	if sub == "update" {
		return true, runUpdateCommand(ctx, rest, merged, source)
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

// printHitJSONForTests keeps the JSON encoding helper referenced when tests
// build the package without the CLI paths.
var _ = json.NewEncoder
