package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"spell/internal/complete"
	"spell/internal/display"
	"spell/internal/spellbook"
)

// toolOverviewJSON is the JSON shape for "spell tool <tool> --json". Tool is
// the ToolInfo record, Groups the first-level group counts (root commands use
// the empty group name), and Entries every full Entry for the tool ordered by
// path.
type toolOverviewJSON struct {
	Tool    *spellbook.ToolInfo `json:"tool"`
	Groups  []spellbook.Group   `json:"groups"`
	Entries []spellbook.Entry   `json:"entries"`
}

// suggestionJSON is the JSON shape for one completion suggestion.
type suggestionJSON struct {
	Text        string `json:"text"`
	Append      string `json:"append"`
	Display     string `json:"display"`
	Description string `json:"description"`
	Kind        string `json:"kind"`
	EntryID     string `json:"entry_id"`
}

// maybeRunToolCommand handles "spell tool <tool>" (and, as a convenience,
// "spell tool <tool> <path...>" as a lookup for that tool) when the first
// positional is "tool" and the second positional resolves to an installed tool
// id, name, or alias. It returns handled=false in every other case so the
// caller can treat the tokens as a normal lookup or search. "tool" is reserved
// as a spell subcommand, so flags after it stay spell flags; a tool with the
// literal id or name "tool" is still reachable as "spell -t tool ..." or via
// "spell tool tool <path>".
func maybeRunToolCommand(ctx context.Context, lib *spellbook.Library, rest []string, cfg *cliConfig, w io.Writer) (bool, error) {
	if len(rest) < 2 || rest[0] != "tool" {
		return false, nil
	}
	catalog := spellbook.Catalog(lib)
	tool, err := catalog.Tool(ctx, rest[1])
	if err != nil {
		if errors.Is(err, spellbook.ErrNotFound) {
			return false, nil
		}
		return true, fmt.Errorf("resolve tool: %w", err)
	}
	if len(rest) > 2 {
		return true, runLookup(ctx, lib, rest[1:], cfg, w)
	}
	return true, runToolOverview(ctx, catalog, tool, cfg, w)
}

// runToolOverview writes the tool overview for tool as JSON or plain text.
func runToolOverview(ctx context.Context, catalog spellbook.Catalog, tool *spellbook.ToolInfo, cfg *cliConfig, w io.Writer) error {
	groups, err := catalog.ToolGroups(ctx, tool.ID)
	if err != nil {
		return fmt.Errorf("load tool groups: %w", err)
	}
	entries, err := catalog.EntriesByTool(ctx, tool.ID)
	if err != nil {
		return fmt.Errorf("load tool entries: %w", err)
	}
	if groups == nil {
		groups = []spellbook.Group{}
	}
	if entries == nil {
		entries = []spellbook.Entry{}
	}
	if cfg.jsonOut {
		return writeJSONValue(w, toolOverviewJSON{Tool: tool, Groups: groups, Entries: entries})
	}
	name := tool.Name
	if name == "" {
		name = tool.ID
	}
	header := name + " (" + tool.ID + ")"
	if tool.Version != "" {
		header += " " + tool.Version
	}
	fmt.Fprintln(w, header)
	if tool.Summary != "" {
		fmt.Fprintln(w, tool.Summary)
	}
	if len(tool.Aliases) > 0 {
		fmt.Fprintln(w, "Aliases: "+strings.Join(tool.Aliases, ", "))
	}
	fmt.Fprintf(w, "Entries: %d\n", len(entries))
	if len(groups) > 0 {
		fmt.Fprintln(w, "\nGroups:")
		for _, g := range groups {
			label := g.Name
			if label == "" {
				label = "(root)"
			}
			fmt.Fprintf(w, "  %-20s %d\n", label, g.Count)
		}
	}
	if len(entries) > 0 {
		fmt.Fprintln(w, "\nCommands:")
		for _, e := range entries {
			fmt.Fprintf(w, "  %-28s %s\n", display.CommandLine(&e, name), e.Summary)
		}
	}
	return nil
}

// plainCandidateSafe reports whether text is safe to emit as one plain
// completion token. Shell completion scripts read one candidate per line and
// insert each line as a token, so candidates containing whitespace, control
// characters, or invalid UTF-8 are skipped.
func plainCandidateSafe(text string) bool {
	if text == "" || !utf8.ValidString(text) {
		return false
	}
	for _, r := range text {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// runComplete writes completion suggestions for the configured line and
// cursor. A cursor below zero or past the end of the line is clamped to the
// end of the line. Text mode prints one "display  description" line per
// suggestion; JSON mode prints an array of suggestion objects. Plain mode
// prints one candidate Text per line with no display path or description, for
// shell completion scripts; it cannot be combined with --json, and empty
// results print nothing.
func runComplete(ctx context.Context, lib *spellbook.Library, cfg *cliConfig, w io.Writer) error {
	if cfg.plainOut && cfg.jsonOut {
		return &exitCoder{err: errors.New("--plain cannot be combined with --json"), code: 2}
	}
	if !cfg.lineProvided {
		msg := `complete requires --line, for example spell complete --line "git com" --cursor 7`
		if cfg.jsonOut {
			return writeErrorJSON(w, msg)
		}
		return &exitCoder{err: errors.New(msg), code: 2}
	}
	line := cfg.line
	cursor := cfg.cursor
	if cursor < 0 || cursor > len(line) {
		cursor = len(line)
	}
	eng := complete.New(spellbook.Catalog(lib))
	sugs, err := eng.Suggest(ctx, line, cursor)
	if err != nil {
		if cfg.jsonOut {
			return writeErrorJSON(w, "completion failed")
		}
		return fmt.Errorf("completion failed: %w", err)
	}
	out := make([]suggestionJSON, 0, len(sugs))
	for _, s := range sugs {
		out = append(out, suggestionJSON{
			Text:        s.Text,
			Append:      s.Append,
			Display:     s.Display,
			Description: s.Description,
			Kind:        string(s.Kind),
			EntryID:     s.EntryID,
		})
	}
	if cfg.plainOut {
		for _, s := range out {
			if plainCandidateSafe(s.Text) {
				fmt.Fprintln(w, s.Text)
			}
		}
		return nil
	}
	if cfg.jsonOut {
		return writeJSONValue(w, out)
	}
	if len(out) == 0 {
		fmt.Fprintln(w, "No suggestions.")
		return nil
	}
	for _, s := range out {
		line := s.Display
		if line == "" {
			line = s.Text
		}
		if s.Description != "" {
			line += "  " + s.Description
		}
		fmt.Fprintln(w, line)
	}
	return nil
}
