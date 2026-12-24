package agent

import (
	"fmt"
	"strings"
	"testing"

	"spell/internal/spellbook"
)

func syntheticEntry(id string, flags int) contextEntry {
	f := make([]spellbook.Flag, 0, flags)
	for i := 0; i < flags; i++ {
		f = append(f, spellbook.Flag{Name: fmt.Sprintf("flag-%02d", i), Type: "string", Description: "Description for flag " + fmt.Sprint(i)})
	}
	return contextEntry{
		Tool:  spellbook.ToolInfo{ID: "awscli", Name: "aws"},
		Entry: spellbook.Entry{ID: id, Tool: "awscli", Path: []string{"ec2", id}, Summary: "summary " + id, Flags: f},
	}
}

func TestBuildMessagesPreservesRelevanceOrder(t *testing.T) {
	entries := []contextEntry{
		syntheticEntry("z-first-relevant", 3),
		syntheticEntry("a-second-relevant", 3),
	}
	msgs := buildMessages("goal", entries, 40000)
	if len(msgs) != 2 {
		t.Fatalf("messages = %d, want 2", len(msgs))
	}
	user := msgs[1].Content
	first := strings.Index(user, "[z-first-relevant]")
	second := strings.Index(user, "[a-second-relevant]")
	if first < 0 || second < 0 {
		t.Fatalf("missing entries in prompt:\n%s", user)
	}
	if first > second {
		t.Fatalf("prompt reordered entries alphabetically: first=%d second=%d", first, second)
	}
}

func TestBuildMessagesBudgetStopsAtCutoff(t *testing.T) {
	entries := []contextEntry{
		syntheticEntry("one", 10),
		syntheticEntry("two", 10),
		syntheticEntry("three", 10),
	}
	full := buildMessages("goal", entries, 1<<20)[1].Content
	budget := strings.Index(full, "[three]")
	if budget < 0 {
		t.Fatal("test setup missing third entry")
	}
	// A budget just above the first two entries but below all three keeps the
	// higher-ranked entries and drops only the trailing one.
	msgs := buildMessages("goal", entries, budget)
	user := msgs[1].Content
	if !strings.Contains(user, "[one]") || !strings.Contains(user, "[two]") {
		t.Fatalf("higher-ranked entries missing:\n%s", user)
	}
	if strings.Contains(user, "[three]") {
		t.Fatalf("entry over budget should be dropped:\n%s", user)
	}
}

func TestFormatEntryShowsManyFlagsCompact(t *testing.T) {
	ce := syntheticEntry("run-instances", 50)
	ce.Tool.Name = "aws"
	ce.Entry.Path = []string{"ec2", "run-instances"}
	ce.Entry.Flags[19] = spellbook.Flag{Name: "instance-type", Type: "string", Description: strings.Repeat("allowed instances ", 20)}
	ce.Entry.Flags[41] = spellbook.Flag{Name: "subnet-id", Type: "string", Description: "The subnet to launch into"}
	block := formatEntry(ce.Tool, ce.Entry)
	if !strings.Contains(block, "--instance-type") {
		t.Fatalf("instance-type flag missing:\n%s", block)
	}
	if !strings.Contains(block, "--subnet-id") {
		t.Fatalf("flag beyond old 40 cap missing:\n%s", block)
	}
	if len(block) > 8000 {
		t.Fatalf("entry block too large: %d bytes", len(block))
	}
}

func TestNewAgentDefaultBudget(t *testing.T) {
	a := New(nil, nil)
	if a.ContextBudget != 40000 {
		t.Fatalf("ContextBudget = %d, want 40000", a.ContextBudget)
	}
}
