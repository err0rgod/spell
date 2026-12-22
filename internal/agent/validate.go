package agent

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"spell/internal/spellbook"
)

// Resolution is the result of validating an argv against the spellbook.
type Resolution struct {
	// Argv is the canonical argument vector, with the canonical tool binary
	// name and canonical command path tokens.
	Argv []string
	// Tool is the resolved tool.
	Tool spellbook.ToolInfo
	// Entry is the resolved command entry.
	Entry spellbook.Entry
	// Flags lists the flags used by the command, in order of appearance.
	Flags []string
	// Operands lists positional operands after the command path.
	Operands []string
}

type toolCache map[string][]spellbook.Entry

// resolveArgv validates argv against the spellbook. When allowed is non-nil,
// the resolved entry must be present in allowed; this enforces that the model
// only recommends commands from the retrieved context.
func resolveArgv(ctx context.Context, store spellbook.Catalog, cache toolCache, argv []string, allowed map[string]struct{}) (*Resolution, error) {
	if len(argv) == 0 {
		return nil, errors.New("empty command")
	}
	for i, a := range argv {
		if strings.TrimSpace(a) == "" {
			return nil, fmt.Errorf("argument %d is empty", i)
		}
		if strings.ContainsRune(a, 0) {
			return nil, fmt.Errorf("argument %d contains a NUL byte", i)
		}
	}
	tool, err := store.Tool(ctx, argv[0])
	if err != nil {
		if errors.Is(err, spellbook.ErrNotFound) {
			return nil, fmt.Errorf("unknown tool %q", argv[0])
		}
		return nil, err
	}
	entries, ok := cache[tool.ID]
	if !ok {
		entries, err = store.CompletionEntries(ctx, tool.ID)
		if err != nil {
			return nil, err
		}
		cache[tool.ID] = entries
	}

	// Match the longest command path prefix from the tokens after the tool.
	var path []string
	i := 1
	for i < len(argv) {
		tok := argv[i]
		if tok == "--" || strings.HasPrefix(tok, "-") {
			break
		}
		next, ok := matchChild(entries, path, tok)
		if !ok {
			if len(path) == 0 {
				return nil, fmt.Errorf("unknown command %q for tool %q", tok, tool.Name)
			}
			break
		}
		path = append(path, next)
		i++
	}
	entry := findEntryByPath(entries, path)
	if entry == nil {
		if len(path) == 0 {
			if i < len(argv) && argv[i] != "--" && !strings.HasPrefix(argv[i], "-") {
				return nil, fmt.Errorf("unknown command %q for tool %q", argv[i], tool.Name)
			}
			return nil, fmt.Errorf("unknown command for tool %q: no command path given", tool.Name)
		}
		return nil, fmt.Errorf("unknown command %q for tool %q", strings.Join(path, " "), tool.Name)
	}
	if allowed != nil {
		if _, ok := allowed[entry.ID]; !ok {
			return nil, fmt.Errorf("command %q (%s) is not in the retrieved spellbook entries", entry.CommandLine(tool.Name), entry.ID)
		}
	}

	res := &Resolution{Tool: *tool, Entry: *entry}
	cmdName := entry.CommandLine(tool.Name)
	rest, usedFlags, operands, err := parseArgs(entry, cmdName, argv[i:])
	if err != nil {
		return nil, err
	}
	res.Flags = usedFlags
	res.Operands = operands
	res.Argv = make([]string, 0, 1+len(entry.Path)+len(rest))
	res.Argv = append(res.Argv, tool.Name)
	res.Argv = append(res.Argv, entry.Path...)
	res.Argv = append(res.Argv, rest...)
	return res, nil
}

// matchChild finds the canonical next path token under prefix matching tok
// case-insensitively.
func matchChild(entries []spellbook.Entry, prefix []string, tok string) (string, bool) {
	for _, e := range entries {
		if len(e.Path) <= len(prefix) {
			continue
		}
		if !pathPrefixEqual(e.Path, prefix) {
			continue
		}
		if strings.EqualFold(e.Path[len(prefix)], tok) {
			return e.Path[len(prefix)], true
		}
	}
	return "", false
}

func pathPrefixEqual(path, prefix []string) bool {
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

func findEntryByPath(entries []spellbook.Entry, path []string) *spellbook.Entry {
	for i := range entries {
		e := &entries[i]
		if len(e.Path) != len(path) {
			continue
		}
		if pathPrefixEqual(e.Path, path) {
			return e
		}
	}
	return nil
}

func isBoolType(t string) bool {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "", "bool", "boolean":
		return true
	}
	return false
}

// parseArgs validates the tokens after the command path. It returns the
// original tokens (for execution), the flag names used, and positional
// operands. Unknown flags are rejected.
func parseArgs(entry *spellbook.Entry, cmdName string, tokens []string) (rest []string, usedFlags []string, operands []string, err error) {
	long := make(map[string]spellbook.Flag, len(entry.Flags))
	short := make(map[string]spellbook.Flag, len(entry.Flags))
	singleDash := false
	for _, f := range entry.Flags {
		long[f.Name] = f
		if f.SingleDash {
			singleDash = true
		}
		if f.Short != "" {
			short[f.Short] = f
		}
	}
	lookupLong := func(name string) (spellbook.Flag, bool) {
		if f, ok := long[name]; ok {
			return f, true
		}
		for k, f := range long {
			if strings.EqualFold(k, name) {
				return f, true
			}
		}
		return spellbook.Flag{}, false
	}
	unknown := func(flag string) error {
		return fmt.Errorf("unknown flag %s for %s", flag, cmdName)
	}
	// takeValue consumes the next token as a flag value.
	takeValue := func(flagName string, idx *int) error {
		if *idx+1 >= len(tokens) {
			return fmt.Errorf("flag %s for %s requires a value", flagName, cmdName)
		}
		*idx = *idx + 1
		return nil
	}

	rest = append(rest, tokens...)
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if tok == "--" {
			operands = append(operands, tokens[i+1:]...)
			break
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			operands = append(operands, tok)
			continue
		}
		if strings.HasPrefix(tok, "--") {
			if singleDash {
				return nil, nil, nil, unknown(tok)
			}
			body := tok[2:]
			if body == "" {
				operands = append(operands, tokens[i+1:]...)
				break
			}
			name, _, hasValue := strings.Cut(body, "=")
			f, ok := lookupLong(name)
			if !ok {
				return nil, nil, nil, unknown("--" + name)
			}
			usedFlags = append(usedFlags, f.Name)
			if !hasValue && !isBoolType(f.Type) {
				if err := takeValue("--"+name, &i); err != nil {
					return nil, nil, nil, err
				}
			}
			continue
		}
		// Single-dash token.
		body := tok[1:]
		if singleDash {
			name, _, hasValue := strings.Cut(body, "=")
			f, ok := lookupLong(name)
			if !ok {
				return nil, nil, nil, unknown("-" + name)
			}
			usedFlags = append(usedFlags, f.Name)
			if !hasValue && !isBoolType(f.Type) {
				if err := takeValue("-"+name, &i); err != nil {
					return nil, nil, nil, err
				}
			}
			continue
		}
		// Short flag or cluster: -f, -fsSL, -m value, -mvalue, -m=value.
		runes := []rune(body)
		for r := 0; r < len(runes); r++ {
			name := string(runes[r])
			f, ok := short[name]
			if !ok {
				return nil, nil, nil, unknown("-" + name)
			}
			usedFlags = append(usedFlags, f.Name)
			if isBoolType(f.Type) || f.Type == "" {
				continue
			}
			// Value-taking short flag: any remainder is its value.
			remainder := strings.TrimPrefix(string(runes[r+1:]), "=")
			if remainder == "" {
				if err := takeValue("-"+name, &i); err != nil {
					return nil, nil, nil, err
				}
			}
			break
		}
	}
	return rest, usedFlags, operands, nil
}

// contextEntry is one retrieved entry with its tool metadata.
type contextEntry struct {
	Tool  spellbook.ToolInfo
	Entry spellbook.Entry
}

// sortContext orders context entries by tool then path for stable prompts.
func sortContext(entries []contextEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Entry.Tool != entries[j].Entry.Tool {
			return entries[i].Entry.Tool < entries[j].Entry.Tool
		}
		return entries[i].Entry.PathString() < entries[j].Entry.PathString()
	})
}
