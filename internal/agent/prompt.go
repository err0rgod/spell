package agent

import (
	"fmt"
	"strings"

	"spell/internal/display"
	"spell/internal/spellbook"
	"spell/internal/textutil"
)

const systemPrompt = `You are Spell's cast agent. You turn a user's goal into exact command-line steps using ONLY the spellbook entries provided in the user message.

Rules:
1. Use only tools, commands, and flags that appear in the provided spellbook entries. Never invent a tool, subcommand, or flag, and never rely on flags from memory.
2. Use the canonical tool binary name shown on the "command:" line of each entry.
3. Each step must start with a provided entry's command path, followed only by flags that belong to that entry (global flags are listed on the entry) and operands.
4. For values you do not know (names, IDs, paths, URLs, bucket names, regions), use an angle-bracket placeholder such as <bucket-name> instead of guessing.
5. Order steps so they can run from top to bottom. Keep the number of steps minimal. If one command achieves the goal, return one step.
6. If a step deletes, overwrites, or otherwise risks data, say so plainly in its explanation and prefer a safer alternative when one fits the goal.
7. If no provided entry fits the goal, return an empty steps list and a short note.
8. Reply with JSON only and no markdown fences, in exactly this shape:
{"steps":[{"argv":["tool","subcommand","--flag","value"],"explanation":"One sentence describing what this step does."}],"note":""}`

// buildMessages assembles the chat messages for one cast request. Entries are
// formatted compactly in the supplied retrieval (relevance) order and stop
// being added once budget bytes are used; at least one entry is always
// included.
func buildMessages(goal string, entries []contextEntry, budget int) []Message {
	var b strings.Builder
	fmt.Fprintf(&b, "Goal: %s\n\nSpellbook entries:\n", goal)
	for i, ce := range entries {
		block := formatEntry(ce.Tool, ce.Entry)
		if i > 0 && b.Len()+len(block) > budget {
			break
		}
		b.WriteString("\n")
		b.WriteString(block)
	}
	user := b.String() + "\n\nReturn the JSON response now."
	return []Message{
		{Role: "system", Content: systemPrompt},
		{Role: "user", Content: user},
	}
}

// formatEntry renders one retrieved entry as compact prompt context.
func formatEntry(tool spellbook.ToolInfo, e spellbook.Entry) string {
	var b strings.Builder
	name := tool.Name
	if name == "" {
		name = tool.ID
	}
	fmt.Fprintf(&b, "[%s]\n", e.ID)
	fmt.Fprintf(&b, "command: %s\n", e.CommandLine(name))
	if e.Synopsis != "" {
		fmt.Fprintf(&b, "synopsis: %s\n", truncateText(e.Synopsis, 240))
	}
	fmt.Fprintf(&b, "summary: %s\n", truncateText(e.Summary, 240))
	if len(e.Args) > 0 {
		b.WriteString("args:\n")
		for i, a := range e.Args {
			if i >= 6 {
				fmt.Fprintf(&b, "  ... and %d more\n", len(e.Args)-i)
				break
			}
			req := ""
			if a.Required {
				req = " (required)"
			}
			if a.Variadic {
				req += " (variadic)"
			}
			desc := truncateText(textutil.NormalizeSpace(a.Description), 140)
			if desc != "" {
				fmt.Fprintf(&b, "  %s%s: %s\n", a.Name, req, desc)
			} else {
				fmt.Fprintf(&b, "  %s%s\n", a.Name, req)
			}
		}
	}
	if len(e.Flags) > 0 {
		b.WriteString("flags:\n")
		for i, f := range e.Flags {
			if i >= 64 {
				fmt.Fprintf(&b, "  ... and %d more flags\n", len(e.Flags)-i)
				break
			}
			names := ""
			if f.Short != "" {
				names = "-" + f.Short + ", "
			}
			names += display.FlagDisplay(f)
			meta := []string{}
			if f.Required {
				meta = append(meta, "required")
			}
			if f.Global {
				meta = append(meta, "global")
			}
			if f.Default != "" {
				meta = append(meta, "default: "+truncateText(f.Default, 40))
			}
			desc := truncateText(textutil.NormalizeSpace(f.Description), 100)
			line := "  " + names
			if len(meta) > 0 {
				line += " [" + strings.Join(meta, ", ") + "]"
			}
			if desc != "" {
				line += ": " + desc
			}
			b.WriteString(line + "\n")
		}
	}
	if len(e.Examples) > 0 {
		b.WriteString("examples:\n")
		for i, ex := range e.Examples {
			if i >= 2 {
				break
			}
			line := "  " + truncateText(textutil.NormalizeSpace(ex.Command), 200)
			if ex.Description != "" {
				line += "  # " + truncateText(textutil.NormalizeSpace(ex.Description), 100)
			}
			b.WriteString(line + "\n")
		}
	}
	return b.String()
}

// truncateText shortens s to at most max runes, appending "..." when cut.
func truncateText(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 3 {
		return string(r[:max])
	}
	return strings.TrimSpace(string(r[:max-3])) + "..."
}
