package rclone

import (
	"spell/internal/cobrahelp"
	"spell/internal/spellbook"
)

// parserConfig configures the shared Cobra help parser for rclone.
var parserConfig = cobrahelp.Config{
	ToolID:          ToolID,
	ToolName:        toolName,
	ToolSummary:     toolSummary,
	FlagGroups:      true,
	ShFenceExamples: true,
	ExtraRiskVerbs:  []string{"rmdir", "rmdirs", "deletefile"},
}

// parseDoc parses one sanitized rclone help page.
func parseDoc(text string) cobrahelp.Doc {
	return cobrahelp.ParseDoc(text, parserConfig)
}

// buildEntry converts one parsed help page into a spellbook entry.
func buildEntry(path []string, d cobrahelp.Doc) spellbook.Entry {
	return cobrahelp.BuildEntry(path, d, parserConfig)
}

// parseGlobalFlagGroups parses the rclone global flag reference.
func parseGlobalFlagGroups(text string) []spellbook.Flag {
	return cobrahelp.ParseGlobalFlagGroups(text)
}
