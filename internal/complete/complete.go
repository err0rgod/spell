// Package complete implements token-aware command-line completion over the
// spellbook. It is shared by the interactive TUI and can be reused by other
// front ends.
package complete

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"spell/internal/spellbook"
)

// Kind describes what a suggestion completes.
type Kind string

const (
	// KindTool suggests a tool binary name or alias.
	KindTool Kind = "tool"
	// KindCommand suggests a subcommand token.
	KindCommand Kind = "command"
	// KindFlag suggests a flag token.
	KindFlag Kind = "flag"
)

// Suggestion is one completion candidate for the token under the cursor.
type Suggestion struct {
	// Text is the full token text to place into the command line.
	Text string
	// Append is the ghost suffix shown after the typed prefix.
	Append string
	// Display is the full display form shown in hint lines.
	Display string
	// Description explains the suggestion.
	Description string
	// Kind is the suggestion category.
	Kind Kind
	// EntryID is the spellbook entry the suggestion came from, when known.
	EntryID string
	// ReplaceStart and ReplaceEnd delimit the token being completed in bytes.
	ReplaceStart int
	ReplaceEnd   int
}

// Engine resolves suggestions using a spellbook catalog. It caches tool lists
// and per-tool entries, so one Engine should be reused for a session.
type Engine struct {
	store spellbook.Catalog

	mu          sync.Mutex
	tools       []spellbook.ToolInfo
	toolsLoaded bool
	entries     map[string][]spellbook.Entry
}

// New creates a completion engine backed by store.
func New(store spellbook.Catalog) *Engine {
	return &Engine{store: store, entries: make(map[string][]spellbook.Entry)}
}

type token struct {
	text  string
	start int
	end   int
}

// scanTokens splits a line into shell-like tokens with byte offsets. Quotes
// and backslash escapes are recognized; the token text is unquoted.
func scanTokens(line string) []token {
	var tokens []token
	i := 0
	for i < len(line) {
		for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		if i >= len(line) {
			break
		}
		start := i
		var b strings.Builder
		var quote byte
		for i < len(line) {
			c := line[i]
			if quote != 0 {
				if c == quote {
					quote = 0
					i++
					continue
				}
				if c == '\\' && quote == '"' && i+1 < len(line) {
					i++
					b.WriteByte(line[i])
					i++
					continue
				}
				b.WriteByte(c)
				i++
				continue
			}
			if c == ' ' || c == '\t' {
				break
			}
			if c == '\'' || c == '"' {
				quote = c
				i++
				continue
			}
			if c == '\\' && i+1 < len(line) {
				i++
				b.WriteByte(line[i])
				i++
				continue
			}
			b.WriteByte(c)
			i++
		}
		tokens = append(tokens, token{text: b.String(), start: start, end: i})
	}
	return tokens
}

// loadTools returns the cached tool list, loading it on first use. Empty
// results are cached too. The catalog query runs outside the lock so
// concurrent front ends are not serialized behind a slow store.
func (e *Engine) loadTools(ctx context.Context) ([]spellbook.ToolInfo, error) {
	e.mu.Lock()
	if e.toolsLoaded {
		tools := e.tools
		e.mu.Unlock()
		return tools, nil
	}
	e.mu.Unlock()
	tools, err := e.store.Tools(ctx)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	if !e.toolsLoaded {
		e.tools = tools
		e.toolsLoaded = true
	}
	tools = e.tools
	e.mu.Unlock()
	return tools, nil
}

// loadEntries returns the cached completion entries for toolID, loading them
// on first use. Empty results are cached too and queries run outside the lock.
func (e *Engine) loadEntries(ctx context.Context, toolID string) ([]spellbook.Entry, error) {
	e.mu.Lock()
	if entries, ok := e.entries[toolID]; ok {
		e.mu.Unlock()
		return entries, nil
	}
	e.mu.Unlock()
	entries, err := e.store.CompletionEntries(ctx, toolID)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	if e.entries == nil {
		e.entries = make(map[string][]spellbook.Entry)
	}
	if existing, ok := e.entries[toolID]; ok {
		entries = existing
	} else {
		e.entries[toolID] = entries
	}
	e.mu.Unlock()
	return entries, nil
}

// Suggest returns completion candidates for the token under cursor. Cursor is
// a byte offset into line. An empty slice with nil error means there is
// nothing to suggest.
func (e *Engine) Suggest(ctx context.Context, line string, cursor int) ([]Suggestion, error) {
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(line) {
		cursor = len(line)
	}
	tokens := scanTokens(line)
	var prior []token
	cur := token{start: cursor, end: cursor}
	found := false
	for _, t := range tokens {
		if cursor > t.start && cursor <= t.end {
			cur = t
			found = true
			break
		}
		if cursor == t.start {
			cur = token{start: cursor, end: cursor}
			found = true
			break
		}
		if t.end < cursor {
			prior = append(prior, t)
		}
	}
	if !found {
		prior = nil
		for _, t := range tokens {
			if t.end < cursor {
				prior = append(prior, t)
			}
		}
		cur = token{start: cursor, end: cursor}
	}
	prefix := line[cur.start:cursor]
	if len(prior) == 0 {
		return e.suggestTools(ctx, prefix, cur)
	}
	tool, err := e.store.Tool(ctx, prior[0].text)
	if err != nil {
		if errors.Is(err, spellbook.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	entries, err := e.loadEntries(ctx, tool.ID)
	if err != nil {
		return nil, err
	}
	// Resolve the deepest command path from the tokens before the cursor.
	// Flags and anything after them are ignored for path resolution.
	var curPath []string
	for _, t := range prior[1:] {
		if strings.HasPrefix(t.text, "-") {
			break
		}
		candidate := append(append([]string(nil), curPath...), t.text)
		if hasPathPrefixEntry(entries, candidate) {
			curPath = candidate
		} else {
			break
		}
	}
	priorTokens := make([]string, 0, len(prior))
	for _, t := range prior[1:] {
		priorTokens = append(priorTokens, t.text)
	}
	if strings.HasPrefix(prefix, "-") {
		return flagSuggestions(entries, tool, curPath, prefix, cur, priorTokens...), nil
	}
	children := childCommands(entries, tool, curPath, prefix, cur)
	if prefix == "" && len(children) > 0 {
		return capSuggestions(children), nil
	}
	if prefix != "" {
		if len(children) > 0 {
			return capSuggestions(children), nil
		}
		// A complete subcommand followed by a non-flag token is likely an
		// argument value; there is nothing deterministic to suggest.
		if len(prior) > 1 && matchesEntryPath(entries, curPath) && len(curPath) == len(prior)-1 {
			return nil, nil
		}
		return nil, nil
	}
	return capSuggestions(flagSuggestions(entries, tool, curPath, "", cur, priorTokens...)), nil
}

func (e *Engine) suggestTools(ctx context.Context, prefix string, cur token) ([]Suggestion, error) {
	tools, err := e.loadTools(ctx)
	if err != nil {
		return nil, err
	}
	lp := strings.ToLower(prefix)
	var out []Suggestion
	for _, t := range tools {
		name := t.Name
		if name == "" {
			name = t.ID
		}
		if strings.HasPrefix(strings.ToLower(name), lp) {
			out = append(out, Suggestion{
				Text: name, Append: foldedSuffix(name, prefix), Display: name, Description: t.Summary,
				Kind: KindTool, ReplaceStart: cur.start, ReplaceEnd: cur.end,
			})
		}
		if prefix == "" {
			continue
		}
		for _, alias := range t.Aliases {
			if !strings.HasPrefix(strings.ToLower(alias), lp) || strings.HasPrefix(strings.ToLower(name), lp) {
				continue
			}
			desc := t.Summary
			if desc != "" {
				desc += " "
			}
			desc += "(alias for " + name + ")"
			out = append(out, Suggestion{
				Text: alias, Append: foldedSuffix(alias, prefix), Display: alias + " (" + name + ")", Description: desc,
				Kind: KindTool, ReplaceStart: cur.start, ReplaceEnd: cur.end,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Text < out[j].Text })
	return capSuggestions(out), nil
}

func hasPathPrefixEntry(entries []spellbook.Entry, path []string) bool {
	for _, e := range entries {
		if pathHasPrefix(e.Path, path) {
			return true
		}
	}
	return false
}

func pathHasPrefix(path, prefix []string) bool {
	if len(path) < len(prefix) {
		return false
	}
	for i := range prefix {
		if !strings.EqualFold(path[i], prefix[i]) {
			return false
		}
	}
	return true
}

func matchesEntryPath(entries []spellbook.Entry, path []string) bool {
	for _, e := range entries {
		if len(e.Path) == len(path) && pathHasPrefix(e.Path, path) {
			return true
		}
	}
	return false
}

// childCommands returns next-token suggestions below curPath.
func childCommands(entries []spellbook.Entry, tool *spellbook.ToolInfo, curPath []string, prefix string, cur token) []Suggestion {
	lp := strings.ToLower(prefix)
	type child struct {
		suggestion Suggestion
		depth      int
	}
	best := make(map[string]child)
	for _, e := range entries {
		if len(e.Path) <= len(curPath) || !pathHasPrefix(e.Path, curPath) {
			continue
		}
		next := e.Path[len(curPath)]
		if !strings.HasPrefix(strings.ToLower(next), lp) {
			continue
		}
		fullPath := append(append([]string(nil), curPath...), next)
		display := tool.Name + " " + strings.Join(fullPath, " ")
		depth := len(e.Path)
		existing, ok := best[next]
		if !ok || depth < existing.depth {
			best[next] = child{
				suggestion: Suggestion{
					Text: next, Append: foldedSuffix(next, prefix), Display: display, Description: e.Summary,
					Kind: KindCommand, EntryID: e.ID, ReplaceStart: cur.start, ReplaceEnd: cur.end,
				},
				depth: depth,
			}
		}
	}
	names := make([]string, 0, len(best))
	for name := range best {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]Suggestion, 0, len(names))
	for _, name := range names {
		out = append(out, best[name].suggestion)
	}
	return out
}

// contextFlags returns the flags available at curPath: flags of the matching
// entry, all its ancestors, and any root entry flags.
func contextFlags(entries []spellbook.Entry, curPath []string) []spellbook.Flag {
	var out []spellbook.Flag
	seen := make(map[string]struct{})
	add := func(flags []spellbook.Flag) {
		for _, f := range flags {
			key := f.Name
			if f.SingleDash {
				key = "-" + key
			}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, f)
		}
	}
	for _, e := range entries {
		if len(e.Path) == 0 {
			add(e.Flags)
			continue
		}
		if len(e.Path) <= len(curPath) && pathHasPrefix(curPath, e.Path) {
			add(e.Flags)
		}
	}
	// If curPath does not resolve to any entry, fall back to flags of the
	// deepest ancestor entries, which the loop above already covers.
	return out
}

func longFlagToken(f spellbook.Flag) string {
	if f.SingleDash {
		return "-" + f.Name
	}
	return "--" + f.Name
}

func flagDisplay(f spellbook.Flag, long bool) string {
	if !long {
		return "-" + f.Short
	}
	tok := longFlagToken(f)
	if f.Type != "" && !strings.EqualFold(f.Type, "bool") && !strings.EqualFold(f.Type, "boolean") {
		tok += " <" + f.Type + ">"
	}
	return tok
}

// flagTakesValue reports whether f consumes a following value token.
func flagTakesValue(f spellbook.Flag) bool {
	t := strings.ToLower(strings.TrimSpace(f.Type))
	return t != "" && t != "bool" && t != "boolean"
}

// findLongFlag returns the index of the flag matching tok's long form
// (--name, --name=value, or single-dash -name, -name=value), or -1.
func findLongFlag(flags []spellbook.Flag, tok string) int {
	for i, f := range flags {
		long := longFlagToken(f)
		if tok == long || strings.HasPrefix(tok, long+"=") {
			return i
		}
	}
	return -1
}

// findShortFlag returns the index of the flag with short letter ch, or -1.
func findShortFlag(flags []spellbook.Flag, ch string) int {
	for i, f := range flags {
		if f.Short != "" && f.Short == ch && !f.SingleDash {
			return i
		}
	}
	return -1
}

// priorFlagUse inspects the tokens typed before the cursor and returns the
// flags already used and whether the cursor sits on a token that is the value
// of a preceding value-taking flag.
func priorFlagUse(flags []spellbook.Flag, priorTokens []string) (used map[string]bool, inValue bool) {
	used = make(map[string]bool)
	for i := 0; i < len(priorTokens); i++ {
		tok := priorTokens[i]
		if tok == "--" {
			break
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			continue
		}
		// Long form first: --name (normal) or -name (single-dash tools).
		if idx := findLongFlag(flags, tok); idx >= 0 {
			f := flags[idx]
			used[f.Name] = true
			if !flagTakesValue(f) || strings.Contains(tok, "=") {
				continue
			}
			if i+1 >= len(priorTokens) {
				inValue = true
				break
			}
			i++
			continue
		}
		if strings.HasPrefix(tok, "--") {
			continue
		}
		// Short flag or short cluster: -a, -am, -mvalue, -m=value.
		body := tok[1:]
		if eq := strings.IndexByte(body, '='); eq >= 0 {
			body = body[:eq]
		}
		for j := 0; j < len(body); j++ {
			ch := body[j : j+1]
			idx := findShortFlag(flags, ch)
			if idx < 0 {
				break
			}
			f := flags[idx]
			used[f.Name] = true
			if flagTakesValue(f) {
				if j+1 >= len(body) && !strings.Contains(tok, "=") {
					if i+1 >= len(priorTokens) {
						inValue = true
					} else {
						i++
					}
				}
				break
			}
		}
		if inValue {
			break
		}
	}
	return used, inValue
}

func flagSuggestions(entries []spellbook.Entry, tool *spellbook.ToolInfo, curPath []string, prefix string, cur token, priorTokens ...string) []Suggestion {
	flags := contextFlags(entries, curPath)
	used, inValue := priorFlagUse(flags, priorTokens)
	if inValue {
		return nil
	}
	lp := strings.ToLower(prefix)
	var longOut, shortOut []Suggestion
	for _, f := range flags {
		if used[f.Name] && !f.Repeatable {
			continue
		}
		long := longFlagToken(f)
		if strings.HasPrefix(strings.ToLower(long), lp) {
			desc := f.Description
			if f.Global {
				if desc != "" {
					desc += " "
				}
				desc += "(global)"
			}
			longOut = append(longOut, Suggestion{
				Text: long, Append: foldedSuffix(long, prefix), Display: flagDisplay(f, true), Description: desc,
				Kind: KindFlag, EntryID: spellbook.NewID(tool.ID, curPath...), ReplaceStart: cur.start, ReplaceEnd: cur.end,
			})
		}
		if f.Short != "" && !strings.HasPrefix(lp, "--") {
			short := "-" + f.Short
			if strings.HasPrefix(strings.ToLower(short), lp) {
				shortOut = append(shortOut, Suggestion{
					Text: short, Append: foldedSuffix(short, prefix), Display: short + ", " + long, Description: f.Description,
					Kind: KindFlag, EntryID: spellbook.NewID(tool.ID, curPath...), ReplaceStart: cur.start, ReplaceEnd: cur.end,
				})
			}
		}
	}
	// For a bare "-" prefix show short flags first, then long flags. For "--"
	// or longer prefixes only matching long flags remain.
	out := append(shortOut, longOut...)
	return out
}

func capSuggestions(s []Suggestion) []Suggestion {
	const maxSuggestions = 120
	if len(s) > maxSuggestions {
		return s[:maxSuggestions]
	}
	return s
}

// foldedSuffix returns the remainder of text after the typed prefix when text
// starts with prefix under case folding. It slices text only when the matched
// prefix has the same byte length in text as in prefix, which is always true
// for ASCII; for non-ASCII letters whose lowercase form differs in UTF-8
// length, slicing could split a rune, so it falls back to strings.TrimPrefix
// and finally to the full text. Care is also needed when folding changes the
// length of an inner rune: the byte length of the folded prefix may still
// equal len(prefix), so the returned suffix is validated and a full-text
// fallback is used if it would start inside a rune.
func foldedSuffix(text, prefix string) string {
	if prefix == "" {
		return text
	}
	if len(prefix) < len(text) && strings.EqualFold(text[:len(prefix)], prefix) && utf8.RuneStart(text[len(prefix)]) {
		return text[len(prefix):]
	}
	if trimmed := strings.TrimPrefix(text, prefix); trimmed != text {
		return trimmed
	}
	if strings.EqualFold(text, prefix) {
		return ""
	}
	return text
}
