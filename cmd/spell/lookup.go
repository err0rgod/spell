package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"spell/internal/agent"
	"spell/internal/config"
	"spell/internal/display"
	"spell/internal/runner"
	"spell/internal/search"
	"spell/internal/spellbook"
)

// statusCoder carries an exit status and optional guidance printed to stderr.
type statusCoder struct {
	msg  string
	code int
}

// Error implements error.
func (e *statusCoder) Error() string { return e.msg }

var errNoTool = errors.New("no tool pack installed")

// stripTrailingJSON removes a trailing --json token from the command path
// tokens of a tool lookup. Tool passthrough stops flag parsing at the first
// known tool token, so the server's "spell <tool> <path...> --json"
// invocation reaches the lookup with --json at the end. It is recognized only
// as the final token and only when jsonOut is not already set (a flag before
// the tool was already parsed). stripped reports whether a token was removed.
func stripTrailingJSON(args []string, jsonOut *bool) (rest []string, stripped bool) {
	rest = args
	if *jsonOut || len(args) == 0 {
		return rest, false
	}
	last := len(args) - 1
	if args[last] != "--json" {
		return rest, false
	}
	out := make([]string, 0, last)
	out = append(out, args[:last]...)
	*jsonOut = true
	return out, true
}

// runLookup resolves either a tool command path or a search query against the
// installed packs and writes the result to w.
func runLookup(ctx context.Context, lib *spellbook.Library, args []string, cfg *cliConfig, w io.Writer) error {
	catalog := spellbook.Catalog(lib)
	if tools, err := catalog.Tools(ctx); err != nil {
		return fmt.Errorf("load tools: %w", err)
	} else if len(tools) == 0 {
		return errNoTool
	}
	eng := search.NewFor(catalog)
	tools, err := catalog.Tools(ctx)
	if err != nil {
		return fmt.Errorf("load tools: %w", err)
	}
	names := display.ToolNameMap(tools)
	// Resolve -t/--tool by id, name, or alias; the search engine filters on
	// canonical tool IDs.
	toolFilter := ""
	if cfg.tool != "" {
		t, err := catalog.Tool(ctx, cfg.tool)
		if err != nil {
			if errors.Is(err, spellbook.ErrNotFound) {
				return &statusCoder{msg: fmt.Sprintf("tool %q is not installed or unknown. Run: spell list or spell add %s", cfg.tool, strings.ToLower(cfg.tool)), code: 1}
			}
			return fmt.Errorf("resolve tool filter: %w", err)
		}
		toolFilter = t.ID
	}

	// A leading token that resolves to a tool turns the rest into a command
	// path lookup with a search fallback.
	if len(args) > 1 {
		if tool, err := catalog.Tool(ctx, args[0]); err == nil {
			rest := append([]string(nil), args[1:]...)
			rest, stripped := stripTrailingJSON(rest, &cfg.jsonOut)
			path := []string{}
			for _, tok := range rest {
				if strings.HasPrefix(tok, "-") {
					break
				}
				path = append(path, tok)
			}
			if len(path) > 0 || stripped {
				entry, err := lookupLongestEntry(ctx, catalog, tool.ID, path)
				if err == nil {
					if cfg.jsonOut {
						return writeEntryJSON(w, entry)
					}
					printAnatomy(w, entry, tool)
					return nil
				}
			}
			if len(rest) == 0 && stripped {
				if cfg.jsonOut {
					return writeJSONValue(w, []hitJSON{})
				}
				fmt.Fprintln(w, "No matching commands.")
				return nil
			}
			query := strings.Join(rest, " ")
			hits, err := eng.Search(ctx, query, search.Options{Tool: tool.ID, Limit: cfg.limit})
			if err != nil {
				return fmt.Errorf("search: %w", err)
			}
			return printHits(w, hits, names, cfg)
		}
		// The user explicitly addressed a known pack that is not installed.
		// Only suggest the install command when the token names a pack in
		// the embedded manifest; otherwise treat the line as a natural
		// language query (for example `spell undo last commit`).
		if packTool, ok := availablePackFor(args[0]); ok {
			msg := fmt.Sprintf("tool %q is not installed. Run: spell add %s", args[0], packTool)
			if cfg.jsonOut {
				return writeErrorJSON(w, msg)
			}
			return &statusCoder{msg: msg, code: 1}
		}
	}
	query := strings.Join(args, " ")
	hits, err := eng.Search(ctx, query, search.Options{Tool: toolFilter, Limit: cfg.limit})
	if err != nil {
		return fmt.Errorf("search: %w", err)
	}
	if len(hits) == 0 {
		if cfg.jsonOut {
			return writeJSONValue(w, []hitJSON{})
		}
		fmt.Fprintf(w, "No matching commands for %q.\n", query)
		fmt.Fprintln(w, "Try rephrasing, or use: spell cast \"<goal>\" for a grounded plan.")
		fmt.Fprintln(w, "Install more tools with: spell add <tool>  (see: spell list)")
		return nil
	}
	return printHits(w, hits, names, cfg)
}

// lookupLongestEntry resolves path exactly, then falls back to the longest
// known command-path prefix. This lets users look up a command with trailing
// operands such as "docker container attach mycontainer" without treating the
// operand as an unknown subcommand. The empty path only resolves the root
// entry, preserving flag-only root lookups such as "curl --json".
func lookupLongestEntry(ctx context.Context, catalog spellbook.Catalog, toolID string, path []string) (*spellbook.Entry, error) {
	if len(path) == 0 {
		return catalog.EntryByPath(ctx, toolID, path)
	}
	var lastErr error
	for n := len(path); n >= 1; n-- {
		entry, err := catalog.EntryByPath(ctx, toolID, path[:n])
		if err == nil {
			return entry, nil
		}
		if !errors.Is(err, spellbook.ErrNotFound) {
			return nil, err
		}
		lastErr = err
	}
	return nil, lastErr
}

// availablePackFor reports whether tok names a pack listed in the embedded
// manifest, returning its canonical tool ID. It lets the CLI tell the user to
// install a known tool while never misclassifying a natural language query as
// an uninstalled tool.
func availablePackFor(tok string) (string, bool) {
	key := strings.ToLower(strings.TrimSpace(tok))
	if key == "" {
		return "", false
	}
	manifest, err := spellbook.EmbeddedManifest()
	if err != nil {
		return "", false
	}
	for _, p := range manifest.Packs {
		if strings.ToLower(p.Tool) == key || (p.Name != "" && strings.ToLower(p.Name) == key) {
			return p.Tool, true
		}
	}
	for _, p := range manifest.Packs {
		for _, a := range p.Aliases {
			if strings.ToLower(a) == key {
				return p.Tool, true
			}
		}
	}
	return "", false
}

func printAnatomy(w io.Writer, entry *spellbook.Entry, tool *spellbook.ToolInfo) {
	for _, line := range display.AnatomyLines(entry, tool) {
		fmt.Fprintln(w, line)
	}
}

// writeJSONValue encodes v as indented JSON followed by a newline.
func writeJSONValue(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// writeEntryJSON prints one full Entry object as a single JSON object.
func writeEntryJSON(w io.Writer, entry *spellbook.Entry) error {
	return writeJSONValue(w, entry)
}

// writeErrorJSON prints {"error": message} to w and returns a silentError so
// main exits non-zero without adding human-readable text.
func writeErrorJSON(w io.Writer, msg string) error {
	_ = writeJSONValue(w, map[string]string{"error": msg})
	return &silentError{code: 1}
}

// hitJSON is the JSON shape for search results. Tool is the canonical tool ID
// (for example "awscli"), ToolName is the binary name (for example "aws"),
// and Path is always an array (empty for root commands).
type hitJSON struct {
	EntryID  string   `json:"entry_id"`
	Tool     string   `json:"tool"`
	ToolName string   `json:"tool_name"`
	Path     []string `json:"path"`
	Summary  string   `json:"summary"`
	Score    float64  `json:"score"`
	Example  string   `json:"example,omitempty"`
	Synopsis string   `json:"synopsis,omitempty"`
}

// hitsJSON converts search hits to their JSON shape.
func hitsJSON(hits []search.Hit, names map[string]string) []hitJSON {
	out := make([]hitJSON, 0, len(hits))
	for _, h := range hits {
		name := names[h.Tool]
		if name == "" {
			name = h.Tool
		}
		path := h.Path
		if path == nil {
			path = []string{}
		}
		out = append(out, hitJSON{
			EntryID:  h.EntryID,
			Tool:     h.Tool,
			ToolName: name,
			Path:     path,
			Summary:  h.Summary,
			Score:    h.Score,
			Example:  h.Example,
			Synopsis: h.Synopsis,
		})
	}
	return out
}

// printHitsJSON writes the search hits as a JSON array.
func printHitsJSON(w io.Writer, hits []search.Hit, names map[string]string) error {
	return writeJSONValue(w, hitsJSON(hits, names))
}

func printHits(w io.Writer, hits []search.Hit, names map[string]string, cfg *cliConfig) error {
	if cfg.jsonOut {
		return printHitsJSON(w, hits, names)
	}
	if len(hits) == 0 {
		fmt.Fprintln(w, "No matching commands.")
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
		fmt.Fprintf(w, "%2d. %-24s %s\n", i+1, cmd, h.Summary)
		if i < 3 {
			if h.Example != "" {
				fmt.Fprintf(w, "    Example: %s\n", h.Example)
			} else if i == 0 && h.Synopsis != "" {
				fmt.Fprintf(w, "    Usage: %s\n", h.Synopsis)
			}
		}
	}
	return nil
}

// runCast resolves the goal with the cast agent and writes either the human
// readable proposal list or, with --json, one result object to w. With
// --json every failure writes {"error": "message"} to w and exits non-zero
// without any stderr text; --json cannot be combined with --run.
//
// In server mode the CLI sends only the goal to the cast server's /api/cast
// endpoint, which performs retrieval and validation against the server
// spellbook with its own provider key. Direct mode retrieves and validates
// locally as before.
func runCast(ctx context.Context, lib *spellbook.Library, goalParts []string, cfg *cliConfig, w io.Writer) error {
	if cfg.jsonOut && cfg.run {
		return writeErrorJSON(w, "--json and --run cannot be combined; --json prints proposals only")
	}
	goal := strings.TrimSpace(strings.Join(goalParts, " "))
	if goal == "" {
		msg := `cast requires a goal, for example spell cast "undo last commit"`
		if cfg.jsonOut {
			return writeErrorJSON(w, msg)
		}
		return &exitCoder{err: errors.New(msg), code: 2}
	}
	provider, configPath, err := config.Load()
	if err != nil {
		if cfg.jsonOut {
			return writeErrorJSON(w, err.Error())
		}
		return err
	}
	if err := provider.Validate(configPath); err != nil {
		if cfg.jsonOut {
			return writeErrorJSON(w, err.Error())
		}
		return &castDisabledError{err: err}
	}
	var result agent.Result
	if provider.ResolvedMode() == config.ModeServer {
		client := agent.NewServerCastClient(provider.ServerURL, provider.ServerToken, provider.Timeout())
		result, err = client.Cast(ctx, goal)
	} else {
		catalog := spellbook.Catalog(lib)
		if tools, err := catalog.Tools(ctx); err != nil {
			return fmt.Errorf("load tools: %w", err)
		} else if len(tools) == 0 {
			if cfg.jsonOut {
				return writeErrorJSON(w, errNoTool.Error())
			}
			return errNoTool
		}
		ag := agent.New(catalog, agent.NewClient(provider))
		result, err = ag.Propose(ctx, goal)
	}
	if err != nil {
		if cfg.jsonOut {
			return writeErrorJSON(w, strings.TrimPrefix(err.Error(), "cast: "))
		}
		return fmt.Errorf("cast: %w", err)
	}
	return renderCastResult(ctx, cfg, w, result)
}

// renderCastResult writes the cast result as JSON or human-readable steps and
// runs the proposed commands when --run is set.
func renderCastResult(ctx context.Context, cfg *cliConfig, w io.Writer, result agent.Result) error {
	if cfg.jsonOut {
		return writeCastJSON(w, result)
	}
	if result.Note != "" && len(result.Proposals) == 0 {
		fmt.Fprintln(w, result.Note)
		return nil
	}

	for i, p := range result.Proposals {
		fmt.Fprintf(w, "[%d/%d] $ %s\n", i+1, len(result.Proposals), runner.FormatArgv(p.Argv))
		for _, line := range strings.Split(p.Explanation, "\n") {
			fmt.Fprintf(w, "      %s\n", line)
		}
		if p.Destructive {
			fmt.Fprintln(w, "      warning: destructive command")
		}
	}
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

// castResultJSON is the exact JSON shape for "spell cast --json". Proposals
// and risk_hints are always arrays (possibly empty), never null. Note and
// Model are always present as strings so the server can decode the struct
// without special-casing omitted fields.
type castResultJSON struct {
	Goal      string             `json:"goal"`
	Proposals []castProposalJSON `json:"proposals"`
	Note      string             `json:"note"`
	Retrieved int                `json:"retrieved"`
	Model     string             `json:"model"`
}

// castProposalJSON is one validated command proposal.
type castProposalJSON struct {
	Argv        []string `json:"argv"`
	Explanation string   `json:"explanation"`
	EntryID     string   `json:"entry_id"`
	Tool        string   `json:"tool"`
	RiskHints   []string `json:"risk_hints"`
	Destructive bool     `json:"destructive"`
}

// castResultToJSON converts an agent result into the stable cast JSON shape.
func castResultToJSON(result agent.Result) castResultJSON {
	out := castResultJSON{
		Goal:      result.Goal,
		Proposals: make([]castProposalJSON, 0, len(result.Proposals)),
		Note:      result.Note,
		Retrieved: result.Retrieved,
		Model:     result.Model,
	}
	for _, p := range result.Proposals {
		argv := append([]string(nil), p.Argv...)
		if argv == nil {
			argv = []string{}
		}
		hints := append([]string(nil), p.RiskHints...)
		if hints == nil {
			hints = []string{}
		}
		out.Proposals = append(out.Proposals, castProposalJSON{
			Argv:        argv,
			Explanation: p.Explanation,
			EntryID:     p.EntryID,
			Tool:        p.Tool,
			RiskHints:   hints,
			Destructive: p.Destructive,
		})
	}
	return out
}

// writeCastJSON prints a cast result as one JSON object.
func writeCastJSON(w io.Writer, result agent.Result) error {
	return writeJSONValue(w, castResultToJSON(result))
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
