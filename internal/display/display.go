// Package display formats spellbook entries and search hits as plain text for
// the CLI and the interactive TUI.
package display

import (
	"fmt"
	"strings"

	"spell/internal/search"
	"spell/internal/spellbook"
)

// CommandLine returns the canonical command line for an entry.
func CommandLine(e *spellbook.Entry, toolName string) string {
	if len(e.Path) == 0 {
		return toolName
	}
	return toolName + " " + strings.Join(e.Path, " ")
}

// FlagToken returns the display token for a flag, for example "--amend" or
// "-var" for single-dash tools.
func FlagToken(f spellbook.Flag) string {
	prefix := "--"
	if f.SingleDash {
		prefix = "-"
	}
	return prefix + f.Name
}

// FlagDisplay returns the flag token plus its value placeholder when known.
func FlagDisplay(f spellbook.Flag) string {
	tok := FlagToken(f)
	if f.Type != "" && !strings.EqualFold(f.Type, "bool") && !strings.EqualFold(f.Type, "boolean") {
		tok += " <" + f.Type + ">"
	}
	return tok
}

// AnatomyLines renders a command anatomy block as lines of plain text.
func AnatomyLines(e *spellbook.Entry, tool *spellbook.ToolInfo) []string {
	toolName := e.Tool
	if tool != nil && tool.Name != "" {
		toolName = tool.Name
	}
	lines := []string{CommandLine(e, toolName)}
	if e.Summary != "" {
		lines = append(lines, e.Summary)
	}
	if e.Synopsis != "" {
		lines = append(lines, "Synopsis: "+e.Synopsis)
	} else if len(e.Usage) > 0 {
		lines = append(lines, "Usage: "+e.Usage[0])
	}
	if e.Explanation != "" && e.Explanation != e.Summary {
		lines = append(lines, "", "About:")
		for _, l := range strings.Split(e.Explanation, "\n") {
			l = strings.TrimSpace(l)
			if l != "" {
				lines = append(lines, "  "+l)
			}
		}
	}
	if len(e.Args) > 0 {
		lines = append(lines, "", "Arguments:")
		for _, a := range e.Args {
			name := a.Name
			if a.Variadic {
				name += "..."
			}
			req := ""
			if a.Required {
				req = " (required)"
			}
			lines = append(lines, fmt.Sprintf("  %-24s %s%s", name, a.Description, req))
		}
	}
	if len(e.Flags) > 0 {
		lines = append(lines, "", "Flags:")
		for _, f := range e.Flags {
			names := ""
			if f.Short != "" {
				names = "-" + f.Short + ", "
			}
			names += FlagDisplay(f)
			suffix := ""
			if f.Required {
				suffix += " (required)"
			}
			if f.Default != "" {
				suffix += " (default: " + f.Default + ")"
			}
			if f.Global {
				suffix += " (global)"
			}
			lines = append(lines, fmt.Sprintf("  %-32s %s%s", names, firstLine(f.Description), suffix))
		}
	}
	if len(e.Examples) > 0 {
		lines = append(lines, "", "Examples:")
		for _, ex := range e.Examples {
			if ex.Description != "" {
				lines = append(lines, "  # "+ex.Description)
			}
			lines = append(lines, "  "+ex.Command)
		}
	}
	if len(e.RiskHints) > 0 {
		lines = append(lines, "", "Risk hints: "+strings.Join(e.RiskHints, ", "))
	}
	if e.SourceRef != "" {
		lines = append(lines, "", "Source: "+e.SourceRef)
	}
	return lines
}

// HitLines renders search hits as numbered plain-text lines.
func HitLines(hits []search.Hit, toolNames map[string]string) []string {
	lines := make([]string, 0, len(hits))
	for i, h := range hits {
		name := toolNames[h.Tool]
		if name == "" {
			name = h.Tool
		}
		cmd := name
		if len(h.Path) > 0 {
			cmd += " " + strings.Join(h.Path, " ")
		}
		lines = append(lines, fmt.Sprintf("%2d. %s  %s", i+1, cmd, h.Summary))
		if i < 3 {
			if h.Example != "" {
				lines = append(lines, "    Example: "+h.Example)
			} else if i == 0 && h.Synopsis != "" {
				lines = append(lines, "    Usage: "+h.Synopsis)
			}
		}
	}
	return lines
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}

// ToolNameMap builds a map from tool ID to canonical binary name.
func ToolNameMap(tools []spellbook.ToolInfo) map[string]string {
	m := make(map[string]string, len(tools))
	for _, t := range tools {
		name := t.Name
		if name == "" {
			name = t.ID
		}
		m[t.ID] = name
	}
	return m
}
