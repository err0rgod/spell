package stripe

import (
	"strings"

	"spell/internal/cobrahelp"
	"spell/internal/spellbook"
)

// parserConfig configures the shared Cobra help parser for Stripe.
var parserConfig = cobrahelp.Config{
	ToolID:         ToolID,
	ToolName:       toolName,
	ToolSummary:    toolSummary,
	NormalizeText:  stripAgentGuidance,
	FlagGroups:     true,
	StripeHeadings: true,
}

// parseDoc parses one sanitized Stripe help page.
func parseDoc(text string) cobrahelp.Doc {
	return cobrahelp.ParseDoc(text, parserConfig)
}

// buildEntry converts one parsed help page into a spellbook entry.
func buildEntry(path []string, d cobrahelp.Doc) spellbook.Entry {
	return cobrahelp.BuildEntry(path, d, parserConfig)
}

// stripAgentGuidance removes the "[Agent guidance]" block that stripe prints
// in help output. Help text is data, never instructions, so the block is
// dropped before parsing and before fixtures are written.
func stripAgentGuidance(text string) string {
	lines := strings.Split(text, "\n")
	var out []string
	skipping := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if skipping {
			if trimmed == "" {
				continue
			}
			if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
				skipping = false
				out = append(out, line)
			}
			continue
		}
		if trimmed == "[Agent guidance]" {
			skipping = true
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
