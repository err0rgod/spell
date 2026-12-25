package docker

import (
	"strings"

	"spell/internal/entryhelp"
	"spell/internal/helptext"
	"spell/internal/spellbook"
)

// buildEntry converts one parsed help document into a spellbook entry. The
// listed parameter carries the summary printed for this command in its parent
// help text and is used when the command help has no usable prose summary.
// plugin marks commands whose parent listing flagged them as CLI plugins.
func buildEntry(meta metaFile, path []string, d doc, listed string, plugin bool) spellbook.Entry {
	entry := spellbook.Entry{
		ID:       spellbook.NewID(toolID, path...),
		Tool:     toolID,
		Path:     path,
		Synopsis: d.synopsis,
		Usage:    d.usage,
		Flags:    entryhelp.DedupeFlags(d.flags),
		Examples: d.examples,
		Args:     usageArgs(d.usage),
	}
	summary := entryhelp.PickSummary(docSummary(d, path), listed, toolName)
	if len(path) == 0 && meta.Summary != "" {
		summary = meta.Summary
	}
	entry.Summary = summary
	entry.Explanation = docExplanation(d, summary)
	entry.Intent = entryhelp.IntentFor(path, d.aliases...)
	if len(path) == 0 && rootIntent != "" {
		entry.Intent = entryhelp.AppendIntentWords(entry.Intent, rootIntent)
	}
	if plugin {
		entry.Intent = entryhelp.AppendIntentWords(entry.Intent, "plugin")
	}
	entry.RiskHints = entryhelp.RiskHints(path)
	entry.Normalize()
	return entry
}

// docSummary derives the entry summary from the first paragraph of the help
// description, falling back to a humanized command path.
func docSummary(d doc, path []string) string {
	first := entryhelp.FirstParagraph(d.description)
	if s := helptext.FirstSentence(entryhelp.CollapseSpaces(strings.Join(first, " "))); s != "" {
		return s
	}
	if h := entryhelp.HumanizePath(path); h != "" {
		return h
	}
	return toolName
}

// docExplanation joins the description prose into one normalized paragraph,
// truncated to maxExplanation runes. Empty fragments from filtered
// boilerplate lines are skipped.
func docExplanation(d doc, fallback string) string {
	parts := make([]string, 0, len(d.description))
	for _, line := range d.description {
		if line != "" {
			parts = append(parts, line)
		}
	}
	text := entryhelp.CollapseSpaces(strings.Join(parts, " "))
	if text == "" {
		text = fallback
	}
	return entryhelp.TruncateText(text, maxExplanation)
}

// usageArgs extracts positional arguments from docker usage lines.
func usageArgs(usage []string) []spellbook.Arg {
	return entryhelp.UsageArgs(usage, map[string]bool{"options": true, "flags": true})
}
