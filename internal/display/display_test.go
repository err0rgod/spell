package display

import (
	"strings"
	"testing"

	"spell/internal/search"
	"spell/internal/spellbook"
)

func sampleEntry() *spellbook.Entry {
	return &spellbook.Entry{
		ID:       "git:commit",
		Tool:     "git",
		Path:     []string{"commit"},
		Summary:  "Record changes to the repository",
		Synopsis: "git commit [<options>]",
		Flags: []spellbook.Flag{
			{Name: "amend", Description: "Replace the tip"},
			{Name: "message", Short: "m", Type: "string", Description: "Commit message", Default: "HEAD"},
			{Name: "no-verify", SingleDash: false, Description: "Bypass hooks", Global: true},
		},
		Args:     []spellbook.Arg{{Name: "pathspec", Variadic: true, Required: true, Description: "Files"}},
		Examples: []spellbook.Example{{Command: "git commit --amend", Description: "Fix the last commit"}},
	}
}

func TestAnatomyLinesIncludesSections(t *testing.T) {
	tool := &spellbook.ToolInfo{ID: "git", Name: "git"}
	lines := AnatomyLines(sampleEntry(), tool)
	joined := strings.Join(lines, "\n")
	for _, want := range []string{
		"git commit",
		"Record changes to the repository",
		"--amend",
		"-m, --message <string>",
		"(default: HEAD)",
		"(global)",
		"Arguments:",
		"pathspec...",
		"Examples:",
		"git commit --amend",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("anatomy missing %q:\n%s", want, joined)
		}
	}
}

func TestAnatomyLinesCommandLineUsesToolName(t *testing.T) {
	tool := &spellbook.ToolInfo{ID: "awscli", Name: "aws"}
	e := &spellbook.Entry{ID: "awscli:s3api:list-buckets", Tool: "awscli", Path: []string{"s3api", "list-buckets"}, Summary: "List buckets"}
	lines := AnatomyLines(e, tool)
	if lines[0] != "aws s3api list-buckets" {
		t.Fatalf("command line = %q", lines[0])
	}
}

func TestFlagTokenAndDisplay(t *testing.T) {
	single := spellbook.Flag{Name: "var", Type: "string", SingleDash: true}
	if got := FlagToken(single); got != "-var" {
		t.Fatalf("FlagToken = %q", got)
	}
	if got := FlagDisplay(single); got != "-var <string>" {
		t.Fatalf("FlagDisplay = %q", got)
	}
	boolean := spellbook.Flag{Name: "amend"}
	if got := FlagDisplay(boolean); got != "--amend" {
		t.Fatalf("bool FlagDisplay = %q", got)
	}
}

func TestHitLines(t *testing.T) {
	hits := []search.Hit{{EntryID: "git:status", Tool: "git", Path: []string{"status"}, Summary: "Show status"}}
	lines := HitLines(hits, map[string]string{"git": "git"})
	if len(lines) != 1 || !strings.Contains(lines[0], "1.") || !strings.Contains(lines[0], "git status") {
		t.Fatalf("HitLines = %v", lines)
	}
}

func TestToolNameMap(t *testing.T) {
	tools := []spellbook.ToolInfo{{ID: "awscli", Name: "aws"}, {ID: "curl"}}
	m := ToolNameMap(tools)
	if m["awscli"] != "aws" || m["curl"] != "curl" {
		t.Fatalf("ToolNameMap = %v", m)
	}
}
