// Package agent implements Spell's grounded cast agent. It retrieves relevant
// spellbook entries with deterministic search, asks a pluggable Completer
// (direct OpenAI-compatible provider or a server-hosted cast proxy) to choose
// among them, and validates every proposed command against the retrieved
// entries before returning it. It never executes commands itself.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"spell/internal/runner"
	"spell/internal/search"
	"spell/internal/spellbook"
	"spell/internal/textutil"
)

// Proposal is a validated command step. Every proposal has been checked
// against the retrieved spellbook entries: the tool, command path, and flags
// all exist there.
type Proposal struct {
	Argv        []string `json:"argv"`
	Explanation string   `json:"explanation"`
	EntryID     string   `json:"entry_id"`
	Tool        string   `json:"tool"`
	RiskHints   []string `json:"risk_hints,omitempty"`
	Destructive bool     `json:"destructive"`
}

// Result is the outcome of a cast request.
type Result struct {
	Goal      string     `json:"goal"`
	Proposals []Proposal `json:"proposals"`
	Note      string     `json:"note,omitempty"`
	Retrieved int        `json:"retrieved"`
	Model     string     `json:"model,omitempty"`
}

// Agent proposes grounded commands for a goal.
type Agent struct {
	Store  spellbook.Catalog
	Search *search.Engine
	// Client is the LLM backend. *Client (direct provider access) satisfies
	// Completer, as can a server-hosted cast proxy client.
	Client Completer

	// MaxEntries bounds how many retrieved entries are sent to the model.
	// Values below one default to 30.
	MaxEntries int
	// ContextBudget bounds the size of the spellbook context in bytes.
	// Values below one default to 64000.
	ContextBudget int
	// MaxSteps bounds the number of steps accepted from the model.
	// Values below one default to 8.
	MaxSteps int
}

// New creates an agent backed by store and client. A nil client leaves the
// agent unconfigured; Propose then returns an error before any lookup.
func New(store spellbook.Catalog, client Completer) *Agent {
	return &Agent{
		Store:         store,
		Search:        search.NewFor(store),
		Client:        client,
		MaxEntries:    30,
		ContextBudget: 64000,
		MaxSteps:      8,
	}
}

// castResponse is the JSON shape requested from the model.
type castResponse struct {
	Steps []struct {
		Argv        []string `json:"argv"`
		Explanation string   `json:"explanation"`
	} `json:"steps"`
	Note string `json:"note"`
}

// Propose retrieves spellbook entries for goal, asks the model for commands,
// and validates every proposed command against the retrieved entries. If no
// entries match the goal, the model is not called.
func (a *Agent) Propose(ctx context.Context, goal string) (Result, error) {
	goal = strings.TrimSpace(goal)
	res := Result{Goal: goal}
	if goal == "" {
		return res, errors.New("cast: goal is empty")
	}
	if a == nil || a.Store == nil || a.Client == nil {
		return res, errors.New("cast: agent is not configured")
	}
	if a.Search == nil {
		a.Search = search.NewFor(a.Store)
	}
	maxEntries := a.MaxEntries
	if maxEntries <= 0 {
		maxEntries = 30
	}
	budget := a.ContextBudget
	if budget <= 0 {
		budget = 64000
	}
	maxSteps := a.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 8
	}

	hits, err := retrieveHits(ctx, a.Search, goal, maxEntries)
	if err != nil {
		return res, fmt.Errorf("cast: retrieve spellbook entries: %w", err)
	}
	tools, err := a.Store.Tools(ctx)
	if err != nil {
		return res, fmt.Errorf("cast: load tools: %w", err)
	}
	toolByID := make(map[string]spellbook.ToolInfo, len(tools))
	for _, t := range tools {
		toolByID[t.ID] = t
	}
	allowed := make(map[string]struct{}, len(hits))
	var retrieved []contextEntry
	for _, h := range hits {
		e, err := a.Store.Entry(ctx, h.EntryID)
		if err != nil {
			if errors.Is(err, spellbook.ErrNotFound) {
				continue
			}
			return res, fmt.Errorf("cast: load entry %s: %w", h.EntryID, err)
		}
		tool, ok := toolByID[e.Tool]
		if !ok {
			continue
		}
		if _, dup := allowed[e.ID]; dup {
			continue
		}
		allowed[e.ID] = struct{}{}
		retrieved = append(retrieved, contextEntry{Tool: tool, Entry: *e})
	}
	res.Retrieved = len(retrieved)
	if len(retrieved) == 0 {
		res.Note = fmt.Sprintf("No spellbook entries match %q.", goal)
		return res, nil
	}

	// Keep the deterministic search relevance order when building the prompt:
	// the most relevant entries must be the first to fit the context budget.
	messages := buildMessages(goal, retrieved, budget)
	var content string
	if gc, ok := a.Client.(GoalCompleter); ok {
		content, err = gc.CompleteGoal(ctx, goal, messages)
	} else {
		content, err = a.Client.Complete(ctx, messages)
	}
	if err != nil {
		return res, fmt.Errorf("cast: %w", err)
	}
	if namer, ok := a.Client.(ModelNamer); ok {
		res.Model = namer.ModelName()
	}
	parsed, err := parseCastResponse(content)
	if err != nil {
		return res, fmt.Errorf("cast: model response rejected: %w", err)
	}
	if len(parsed.Steps) > maxSteps {
		return res, fmt.Errorf("cast: model proposed %d steps, which exceeds the limit of %d", len(parsed.Steps), maxSteps)
	}
	if len(parsed.Steps) == 0 {
		res.Note = strings.TrimSpace(parsed.Note)
		if res.Note == "" {
			res.Note = "The model did not propose a command for this goal."
		}
		return res, nil
	}

	cache := make(toolCache)
	for i, step := range parsed.Steps {
		resolved, err := resolveArgv(ctx, a.Store, cache, step.Argv, allowed)
		if err != nil {
			return Result{Goal: goal, Retrieved: res.Retrieved}, fmt.Errorf("cast: proposal rejected at step %d (%s): %w", i+1, runner.FormatArgv(step.Argv), err)
		}
		explanation := textutil.NormalizeSpace(step.Explanation)
		if explanation == "" {
			explanation = resolved.Entry.Summary
		}
		res.Proposals = append(res.Proposals, Proposal{
			Argv:        resolved.Argv,
			Explanation: explanation,
			EntryID:     resolved.Entry.ID,
			Tool:        resolved.Entry.Tool,
			RiskHints:   append([]string(nil), resolved.Entry.RiskHints...),
			Destructive: runner.IsDestructive(resolved.Argv, resolved.Entry.RiskHints),
		})
	}
	return res, nil
}

// goalClauseSep splits compound goals on common conjunctions and separators
// so each requested action can retrieve its own spellbook entries.
var goalClauseSep = regexp.MustCompile(`(?i)\s+(?:and|then)\s+|;|,`)

// splitGoalClauses breaks a goal into its action clauses, dropping empty and
// duplicate clauses while preserving their order.
func splitGoalClauses(goal string) []string {
	parts := goalClauseSep.Split(goal, -1)
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		key := strings.ToLower(p)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, p)
	}
	return out
}

// retrieveHits searches the spellbook for every clause of a compound goal and
// merges the results round-robin by rank. Interleaving clause results keeps
// each clause's best entries near the front of the relevance-ordered context
// so the context budget never pushes a later requested action out.
func retrieveHits(ctx context.Context, eng *search.Engine, goal string, limit int) ([]search.Hit, error) {
	clauses := splitGoalClauses(goal)
	if len(clauses) <= 1 {
		return eng.Search(ctx, goal, search.Options{Limit: limit, PathRecall: true})
	}
	perClause := make([][]search.Hit, 0, len(clauses))
	for _, clause := range clauses {
		hits, err := eng.Search(ctx, clause, search.Options{Limit: limit, PathRecall: true})
		if err != nil {
			return nil, err
		}
		if len(hits) > 0 {
			perClause = append(perClause, hits)
		}
	}
	if len(perClause) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, limit)
	out := make([]search.Hit, 0, limit)
	for round := 0; len(out) < limit; round++ {
		progress := false
		for _, hits := range perClause {
			if round >= len(hits) {
				continue
			}
			progress = true
			h := hits[round]
			if _, dup := seen[h.EntryID]; dup {
				continue
			}
			seen[h.EntryID] = struct{}{}
			out = append(out, h)
			if len(out) >= limit {
				break
			}
		}
		if !progress {
			break
		}
	}
	return out, nil
}

// parseCastResponse extracts the JSON object from model content. It tolerates
// markdown code fences and leading or trailing prose around the JSON object.
func parseCastResponse(content string) (castResponse, error) {
	var out castResponse
	text := strings.TrimSpace(content)
	text = strings.TrimPrefix(text, "```json")
	text = strings.TrimPrefix(text, "```JSON")
	text = strings.TrimPrefix(text, "```")
	text = strings.TrimSuffix(text, "```")
	text = strings.TrimSpace(text)
	start := strings.IndexByte(text, '{')
	end := strings.LastIndexByte(text, '}')
	if start < 0 || end < start {
		return out, errors.New("response did not contain a JSON object")
	}
	raw := text[start : end+1]
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return out, fmt.Errorf("invalid JSON response: %w", err)
	}
	return out, nil
}

// HasPlaceholder reports whether any argument contains an angle-bracket
// placeholder such as <bucket-name>. Commands with placeholders are shown to
// the user but must not be executed until the values are filled in.
func HasPlaceholder(argv []string) bool {
	for _, a := range argv {
		open := strings.IndexByte(a, '<')
		if open < 0 {
			continue
		}
		if strings.IndexByte(a[open+1:], '>') > 0 {
			return true
		}
	}
	return false
}

// ToRunnerCommands converts validated proposals into runner commands.
func ToRunnerCommands(proposals []Proposal) []runner.Command {
	cmds := make([]runner.Command, 0, len(proposals))
	for _, p := range proposals {
		cmds = append(cmds, runner.Command{
			Argv:        append([]string(nil), p.Argv...),
			Explanation: p.Explanation,
			Destructive: p.Destructive,
			RiskHints:   append([]string(nil), p.RiskHints...),
			Tool:        p.Tool,
			EntryID:     p.EntryID,
		})
	}
	return cmds
}
