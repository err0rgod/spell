package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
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

// runLookup resolves either a tool command path or a search query against the
// installed packs.
func runLookup(ctx context.Context, lib *spellbook.Library, args []string, cfg *cliConfig) error {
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
			path := []string{}
			for _, tok := range args[1:] {
				if strings.HasPrefix(tok, "-") {
					break
				}
				path = append(path, tok)
			}
			entry, err := catalog.EntryByPath(ctx, tool.ID, path)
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
		// The user explicitly addressed a known pack that is not installed.
		// Only suggest the install command when the token names a pack in
		// the embedded manifest; otherwise treat the line as a natural
		// language query (for example `spell undo last commit`).
		if packTool, ok := availablePackFor(args[0]); ok {
			return &statusCoder{
				msg:  fmt.Sprintf("tool %q is not installed. Run: spell add %s", args[0], packTool),
				code: 1,
			}
		}
	}
	query := strings.Join(args, " ")
	hits, err := eng.Search(ctx, query, search.Options{Tool: toolFilter, Limit: cfg.limit})
	if err != nil {
		return fmt.Errorf("search: %w", err)
	}
	if len(hits) == 0 {
		fmt.Printf("No matching commands for %q.\n", query)
		fmt.Println("Install more tools with: spell add <tool>  (see: spell list)")
		return nil
	}
	return printHits(hits, names, cfg)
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

func runCast(ctx context.Context, lib *spellbook.Library, goalParts []string, cfg *cliConfig) error {
	goal := strings.TrimSpace(strings.Join(goalParts, " "))
	if goal == "" {
		return &exitCoder{err: errors.New(`cast requires a goal, for example spell cast "undo last commit"`), code: 2}
	}
	catalog := spellbook.Catalog(lib)
	if tools, err := catalog.Tools(ctx); err != nil {
		return fmt.Errorf("load tools: %w", err)
	} else if len(tools) == 0 {
		return errNoTool
	}
	provider, configPath, err := config.Load()
	if err != nil {
		return err
	}
	if err := provider.Validate(configPath); err != nil {
		return &castDisabledError{err: err}
	}
	ag := agent.New(catalog, agent.NewClient(provider))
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
