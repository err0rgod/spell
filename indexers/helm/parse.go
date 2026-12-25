package helm

import (
	"spell/internal/cobrahelp"
	"spell/internal/spellbook"
)

// parserConfig configures the shared Cobra help parser for Helm.
var parserConfig = cobrahelp.Config{
	ToolID:       ToolID,
	ToolName:     toolName,
	ToolSummary:  toolSummary,
	LongExamples: true,
}

// parseDoc parses one sanitized Helm help page.
func parseDoc(text string) cobrahelp.Doc {
	return cobrahelp.ParseDoc(text, parserConfig)
}

// buildEntry converts one parsed help page into a spellbook entry.
func buildEntry(path []string, d cobrahelp.Doc) spellbook.Entry {
	return cobrahelp.BuildEntry(path, d, parserConfig)
}
