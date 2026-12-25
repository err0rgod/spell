package agent

import (
	"context"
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

func TestFormatEntryIncludesGoalRelevantOmittedFlags(t *testing.T) {
	ce := syntheticEntry("docker:run", 100)
	ce.Tool = spellbook.ToolInfo{ID: "docker", Name: "docker"}
	ce.Entry.Path = []string{"run"}
	ce.Entry.Summary = "Create and run a new container from an image"
	for i := range ce.Entry.Flags {
		ce.Entry.Flags[i].Description = "Generic container runtime option"
	}
	ce.Entry.Flags[35] = spellbook.Flag{Name: "expose", Type: "list", Description: "Expose a port or a range of ports"}
	ce.Entry.Flags[76] = spellbook.Flag{Name: "publish", Short: "p", Type: "list", Description: "Publish a container's port(s) to the host"}
	ce.Entry.Flags[77] = spellbook.Flag{Name: "publish-all", Short: "P", Type: "bool", Description: "Publish all exposed ports to random ports"}

	goal := "create a redis container in docker with outbounding the redis default port"
	block := formatEntry(ce.Tool, ce.Entry, goal)
	for _, want := range []string{
		"--expose",
		"including flags relevant to the goal",
		"-p, --publish",
		"Publish a container's port(s) to the host",
		"-P, --publish-all",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("goal-aware entry block missing %q:\n%s", want, block)
		}
	}
	if strings.Contains(block, "--flag-99") {
		t.Errorf("generic omitted flag should not be included:\n%s", block)
	}

	msgs := buildMessages(goal, []contextEntry{ce}, 64000)
	if user := msgs[1].Content; !strings.Contains(user, "-p, --publish") {
		t.Errorf("buildMessages dropped the goal-relevant publish flag:\n%s", user)
	}
}

func TestFormatEntryWithoutGoalKeepsOriginalCap(t *testing.T) {
	ce := syntheticEntry("docker:run", 80)
	block := formatEntry(ce.Tool, ce.Entry)
	if !strings.Contains(block, "... and 16 more flags") {
		t.Errorf("cap notice missing:\n%s", block)
	}
	if strings.Contains(block, "--flag-64") {
		t.Errorf("flag beyond cap should stay omitted without a goal:\n%s", block)
	}
}

func TestNewAgentDefaultBudget(t *testing.T) {
	a := New(nil, nil)
	if a.ContextBudget != 64000 {
		t.Fatalf("ContextBudget = %d, want 64000", a.ContextBudget)
	}
	if a.MaxEntries != 30 {
		t.Fatalf("MaxEntries = %d, want 30", a.MaxEntries)
	}
}

func TestSplitGoalClauses(t *testing.T) {
	cases := []struct {
		goal string
		want []string
	}{
		{"amend the last commit", []string{"amend the last commit"}},
		{"create a ec2 instance t3.medium and allocate a elastic ip to it", []string{"create a ec2 instance t3.medium", "allocate a elastic ip to it"}},
		{"stop the service, deploy the app; verify health", []string{"stop the service", "deploy the app", "verify health"}},
		{"deploy and deploy", []string{"deploy"}},
		{"  and  ", nil},
	}
	for _, tc := range cases {
		got := splitGoalClauses(tc.goal)
		if len(got) != len(tc.want) {
			t.Fatalf("splitGoalClauses(%q) = %v, want %v", tc.goal, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("splitGoalClauses(%q)[%d] = %q, want %q", tc.goal, i, got[i], tc.want[i])
			}
		}
	}
}

func TestProposeCompoundGoalRetrievesEveryClause(t *testing.T) {
	llm := newFakeLLM(t, `{"steps":[],"note":"nothing"}`)
	ag := newTestAgent(t, llm)
	res, err := ag.Propose(context.Background(), "amend the last commit and list s3 buckets")
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if llm.calls.Load() != 1 {
		t.Fatalf("expected one provider call, got %d", llm.calls.Load())
	}
	if res.Retrieved < 2 {
		t.Fatalf("retrieved = %d, want entries from both clauses", res.Retrieved)
	}
	user := llm.last.Messages[1].Content
	for _, want := range []string{"[git:commit]", "[awscli:s3api:list-buckets]"} {
		if !strings.Contains(user, want) {
			t.Fatalf("compound goal prompt missing %q:\n%s", want, user)
		}
	}
}
