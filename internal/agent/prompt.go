package agent

import (
	"fmt"
	"sort"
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
4. Distinguish similar flags by their documented descriptions. When several flags could apply, choose the one whose documented effect satisfies the goal; prefer a flag that publishes, maps, or makes a resource reachable externally over one that only exposes or lists it, and use the flag's documented value shape (for example host:container mappings when publishing ports).
5. For values you do not know (names, IDs, paths, URLs, bucket names, regions), use an angle-bracket placeholder such as <bucket-name> instead of guessing.
6. Order steps so they can run from top to bottom. Keep the number of steps minimal. If one command achieves the goal, return one step.
7. If a step deletes, overwrites, or otherwise risks data, say so plainly in its explanation and prefer a safer alternative when one fits the goal.
8. If no provided entry fits the goal, return an empty steps list and a short note.
9. Reply with JSON only and no markdown fences, in exactly this shape:
{"steps":[{"argv":["tool","subcommand","--flag","value"],"explanation":"One sentence describing what this step does."}],"note":""}`

// buildMessages assembles the chat messages for one cast request. Entries are
// formatted compactly in the supplied retrieval (relevance) order and stop
// being added once budget bytes are used; at least one entry is always
// included.
func buildMessages(goal string, entries []contextEntry, budget int) []Message {
	var b strings.Builder
	fmt.Fprintf(&b, "Goal: %s\n\nSpellbook entries:\n", goal)
	for i, ce := range entries {
		block := formatEntry(ce.Tool, ce.Entry, goal)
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

// formatEntry renders one retrieved entry as compact prompt context. When
// goal is supplied, flags omitted by the context cap that are especially
// relevant to the goal are appended after the cap notice so useful options are
// not hidden behind an arbitrary flag position.
func formatEntry(tool spellbook.ToolInfo, e spellbook.Entry, goal ...string) string {
	var b strings.Builder
	goalText := ""
	if len(goal) > 0 {
		goalText = goal[0]
	}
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
		limit := 64
		if limit > len(e.Flags) {
			limit = len(e.Flags)
		}
		for i := 0; i < limit; i++ {
			b.WriteString(formatFlagLine(e.Flags[i]))
		}
		if len(e.Flags) > limit {
			relevant := goalRelevantFlags(e.Flags, limit, goalText)
			if len(relevant) > 0 {
				fmt.Fprintf(&b, "  ... %d more flags, including flags relevant to the goal:\n", len(e.Flags)-limit)
				for _, f := range relevant {
					b.WriteString(formatFlagLine(f))
				}
			} else {
				fmt.Fprintf(&b, "  ... and %d more flags\n", len(e.Flags)-limit)
			}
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

// formatFlagLine renders one flag as a compact prompt line.
func formatFlagLine(f spellbook.Flag) string {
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
	return line + "\n"
}

// maxRelevantFlags bounds how many goal-relevant flags beyond the context cap
// are added to one entry block.
const maxRelevantFlags = 12

// goalFlagStopTokens are common request words that do not identify a flag on
// their own.
var goalFlagStopTokens = map[string]struct{}{
	"the": {}, "and": {}, "for": {}, "with": {}, "from": {}, "into": {},
	"that": {}, "this": {}, "these": {}, "those": {}, "are": {}, "was": {},
	"were": {}, "will": {}, "can": {}, "could": {}, "should": {}, "would": {},
	"have": {}, "has": {}, "had": {}, "not": {}, "but": {}, "all": {}, "any": {},
	"some": {}, "new": {}, "create": {}, "make": {}, "run": {}, "using": {},
	"use": {}, "via": {}, "per": {}, "about": {}, "want": {}, "need": {},
}

// flagTokenSets holds the tokenized name and description of one flag.
type flagTokenSets struct {
	name map[string]struct{}
	desc map[string]struct{}
}

// goalRelevantFlags selects flags after start whose documented names or
// descriptions match goal terms, weighting terms that occur in only a few
// flags so generic words such as "container" do not crowd out specific ones
// such as "port". It returns nil when goal is empty so callers without a goal
// keep the original context-cap behavior.
func goalRelevantFlags(all []spellbook.Flag, start int, goal string) []spellbook.Flag {
	if start >= len(all) || strings.TrimSpace(goal) == "" {
		return nil
	}
	goalTokens := goalFlagTokens(goal)
	if len(goalTokens) == 0 {
		return nil
	}
	flagSets := make([]flagTokenSets, len(all))
	df := make(map[string]int, len(goalTokens))
	for i, f := range all {
		flagSets[i] = flagTokenSets{
			name: flagTokenSet(f.Name),
			desc: flagTokenSet(f.Description),
		}
		for _, tok := range goalTokens {
			if flagSetHasTerm(flagSets[i], tok) {
				df[tok]++
			}
		}
	}
	type scoredFlag struct {
		index int
		score float64
	}
	var candidates []scoredFlag
	for i := start; i < len(all); i++ {
		score := 0.0
		for _, tok := range goalTokens {
			weight := 1.0 / float64(1+df[tok])
			if flagSetContains(flagSets[i].name, tok) {
				score += 6.0 * weight
			}
			if flagSetContains(flagSets[i].desc, tok) {
				score += 1.0 * weight
			}
		}
		if score > 0 {
			candidates = append(candidates, scoredFlag{index: i, score: score})
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		return candidates[i].index < candidates[j].index
	})
	threshold := candidates[0].score * 0.25
	out := make([]spellbook.Flag, 0, maxRelevantFlags)
	for _, c := range candidates {
		if len(out) >= maxRelevantFlags || c.score < threshold {
			break
		}
		out = append(out, all[c.index])
	}
	return out
}

// goalFlagTokens returns unique lowercase goal terms that can identify flags.
func goalFlagTokens(goal string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, tok := range textutil.Tokenize(goal) {
		tok = strings.ToLower(strings.TrimSpace(tok))
		if len(tok) < 2 || seen[tok] {
			continue
		}
		if _, stop := goalFlagStopTokens[tok]; stop {
			continue
		}
		seen[tok] = true
		out = append(out, tok)
	}
	return out
}

// flagTokenSet tokenizes one flag name or description.
func flagTokenSet(text string) map[string]struct{} {
	set := make(map[string]struct{})
	for _, tok := range textutil.Tokenize(text) {
		tok = strings.ToLower(strings.TrimSpace(tok))
		if tok != "" {
			set[tok] = struct{}{}
		}
	}
	return set
}

// flagSetContains reports whether set contains tok or a close inflection of
// it, so "port" matches "ports" and "publish" matches "published".
func flagSetContains(set map[string]struct{}, tok string) bool {
	if _, ok := set[tok]; ok {
		return true
	}
	if len(tok) < 4 {
		return false
	}
	for term := range set {
		if len(term) >= 4 && (strings.HasPrefix(term, tok) || strings.HasPrefix(tok, term)) {
			return true
		}
	}
	return false
}

// flagSetHasTerm reports whether a flag's name or description matches tok.
func flagSetHasTerm(sets flagTokenSets, tok string) bool {
	return flagSetContains(sets.name, tok) || flagSetContains(sets.desc, tok)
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
