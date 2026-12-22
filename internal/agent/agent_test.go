package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"spell/internal/config"
	"spell/internal/testbook"
)

func providerFor(baseURL, key string) config.Provider {
	return config.Provider{
		Name:       "test",
		BaseURL:    baseURL,
		Model:      "test-model",
		APIKey:     key,
		TimeoutSec: 5,
		MaxTokens:  512,
	}
}

type fakeLLM struct {
	server *httptest.Server
	calls  atomic.Int32
	last   chatRequest
	lastAu string
	reply  func(w http.ResponseWriter, r *http.Request, req chatRequest)
}

func newFakeLLM(t *testing.T, content string) *fakeLLM {
	t.Helper()
	f := &fakeLLM{}
	f.reply = func(w http.ResponseWriter, _ *http.Request, _ chatRequest) {
		writeCompletion(w, content)
	}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		f.lastAu = r.Header.Get("Authorization")
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		f.last = req
		f.reply(w, r, req)
	}))
	t.Cleanup(f.server.Close)
	return f
}

func writeCompletion(w http.ResponseWriter, content string) {
	w.Header().Set("Content-Type", "application/json")
	resp := map[string]any{
		"choices": []map[string]any{
			{"message": map[string]string{"role": "assistant", "content": content}, "finish_reason": "stop"},
		},
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func newTestAgent(t *testing.T, llm *fakeLLM) *Agent {
	t.Helper()
	store := testbook.BuildStore(t)
	client := NewClientWithHTTP(providerFor(llm.server.URL, "test-key"), &http.Client{Timeout: 5 * time.Second})
	return New(store, client)
}

func TestProposeValidCommand(t *testing.T) {
	llm := newFakeLLM(t, "```json\n"+`{"steps":[{"argv":["git","commit","--amend","--no-verify"],"explanation":"Amend the last commit without running hooks."}],"note":""}`+"\n```")
	ag := newTestAgent(t, llm)

	res, err := ag.Propose(context.Background(), "amend the last commit")
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if llm.calls.Load() != 1 {
		t.Fatalf("expected one provider call, got %d", llm.calls.Load())
	}
	if llm.lastAu != "Bearer test-key" {
		t.Fatalf("unexpected Authorization header: %q", llm.lastAu)
	}
	if llm.last.Model != "test-model" {
		t.Fatalf("unexpected model: %q", llm.last.Model)
	}
	if len(llm.last.Messages) != 2 || llm.last.Messages[0].Role != "system" || llm.last.Messages[1].Role != "user" {
		t.Fatalf("unexpected messages: %+v", llm.last.Messages)
	}
	userMsg := llm.last.Messages[1].Content
	for _, want := range []string{"Goal: amend the last commit", "[git:commit]", "command: git commit", "--amend", "git:reset"} {
		if !strings.Contains(userMsg, want) {
			t.Fatalf("prompt missing %q:\n%s", want, userMsg)
		}
	}
	if strings.Contains(userMsg, "docker:run") {
		t.Fatalf("prompt should not include irrelevant entries:\n%s", userMsg)
	}
	if res.Retrieved == 0 || len(res.Proposals) != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
	p := res.Proposals[0]
	if strings.Join(p.Argv, " ") != "git commit --amend --no-verify" {
		t.Fatalf("unexpected argv: %v", p.Argv)
	}
	if p.EntryID != "git:commit" || p.Tool != "git" || p.Destructive {
		t.Fatalf("unexpected proposal: %+v", p)
	}
	if p.Explanation != "Amend the last commit without running hooks." {
		t.Fatalf("unexpected explanation: %q", p.Explanation)
	}
	if res.Model != "test-model" {
		t.Fatalf("unexpected model in result: %q", res.Model)
	}
}

func TestProposeRejectsInventedFlag(t *testing.T) {
	llm := newFakeLLM(t, `{"steps":[{"argv":["git","commit","--allow-empty-message"],"explanation":"Allow an empty message."}]}`)
	ag := newTestAgent(t, llm)
	res, err := ag.Propose(context.Background(), "commit with an empty message")
	if err == nil {
		t.Fatalf("expected rejection, got result %+v", res)
	}
	if !strings.Contains(err.Error(), "unknown flag --allow-empty-message") {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Proposals) != 0 {
		t.Fatalf("rejected proposals must not be returned: %+v", res.Proposals)
	}
}

func TestProposeRejectsUnknownTool(t *testing.T) {
	llm := newFakeLLM(t, `{"steps":[{"argv":["frobctl","deploy","--now"],"explanation":"Deploy now."}]}`)
	ag := newTestAgent(t, llm)
	_, err := ag.Propose(context.Background(), "deploy to render")
	if err == nil || !strings.Contains(err.Error(), `unknown tool "frobctl"`) {
		t.Fatalf("expected unknown tool rejection, got %v", err)
	}
}

func TestProposeRejectsUnretrievedEntry(t *testing.T) {
	llm := newFakeLLM(t, `{"steps":[{"argv":["docker","run","alpine"],"explanation":"Run a container."}]}`)
	ag := newTestAgent(t, llm)
	_, err := ag.Propose(context.Background(), "amend the last commit")
	if err == nil || !strings.Contains(err.Error(), "not in the retrieved spellbook entries") {
		t.Fatalf("expected unretrieved entry rejection, got %v", err)
	}
}

func TestProposeRejectsInvalidLaterStepAtomically(t *testing.T) {
	llm := newFakeLLM(t, `{"steps":[
		{"argv":["git","commit","--amend"],"explanation":"Amend the commit."},
		{"argv":["git","push","--force-with-lease"],"explanation":"Push safely."}
	]}`)
	ag := newTestAgent(t, llm)
	res, err := ag.Propose(context.Background(), "amend last commit and push")
	if err == nil || !strings.Contains(err.Error(), "step 2") || !strings.Contains(err.Error(), "unknown flag --force-with-lease") {
		t.Fatalf("expected step 2 rejection, got %v", err)
	}
	if len(res.Proposals) != 0 {
		t.Fatalf("partial proposals must not be returned: %+v", res.Proposals)
	}
}

func TestProposePlaceholderAndAlias(t *testing.T) {
	llm := newFakeLLM(t, `{"steps":[{"argv":["aws","s3api","put-object","--bucket","<bucket-name>","--key","<key>","--body","<file>"],"explanation":"Upload <file> to <bucket-name> as <key>."}]}`)
	ag := newTestAgent(t, llm)
	res, err := ag.Propose(context.Background(), "upload object to bucket")
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if len(res.Proposals) != 1 {
		t.Fatalf("unexpected proposals: %+v", res.Proposals)
	}
	p := res.Proposals[0]
	if p.EntryID != "awscli:s3api:put-object" || p.Tool != "awscli" {
		t.Fatalf("unexpected proposal: %+v", p)
	}
	if !HasPlaceholder(p.Argv) {
		t.Fatalf("expected placeholder detection for %v", p.Argv)
	}
}

func TestProposeNoRetrievedEntriesSkipsModel(t *testing.T) {
	llm := newFakeLLM(t, `{"steps":[]}`)
	ag := newTestAgent(t, llm)
	res, err := ag.Propose(context.Background(), "zzzzqqqq")
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if llm.calls.Load() != 0 {
		t.Fatalf("model should not be called when nothing is retrieved")
	}
	if res.Retrieved != 0 || res.Note == "" || len(res.Proposals) != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestProposeZeroSteps(t *testing.T) {
	llm := newFakeLLM(t, `{"steps":[],"note":"No safe command fits."}`)
	ag := newTestAgent(t, llm)
	res, err := ag.Propose(context.Background(), "amend last commit")
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if res.Note != "No safe command fits." || len(res.Proposals) != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestProposeInvalidJSON(t *testing.T) {
	llm := newFakeLLM(t, "I think you should run git commit --amend.")
	ag := newTestAgent(t, llm)
	_, err := ag.Propose(context.Background(), "amend last commit")
	if err == nil || !strings.Contains(err.Error(), "model response rejected") {
		t.Fatalf("expected JSON rejection, got %v", err)
	}
}

func TestProposeStepLimit(t *testing.T) {
	llm := newFakeLLM(t, `{"steps":[
		{"argv":["git","status"],"explanation":"a"},
		{"argv":["git","status"],"explanation":"b"},
		{"argv":["git","status"],"explanation":"c"}
	]}`)
	ag := newTestAgent(t, llm)
	ag.MaxSteps = 2
	_, err := ag.Propose(context.Background(), "show git status")
	if err == nil || !strings.Contains(err.Error(), "exceeds the limit") {
		t.Fatalf("expected step limit error, got %v", err)
	}
}

func TestProposeProviderErrors(t *testing.T) {
	t.Run("unauthorized", func(t *testing.T) {
		llm := newFakeLLM(t, "")
		llm.reply = func(w http.ResponseWriter, _ *http.Request, _ chatRequest) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid api key"}}`))
		}
		ag := newTestAgent(t, llm)
		_, err := ag.Propose(context.Background(), "amend last commit")
		if err == nil || !strings.Contains(err.Error(), "rejected the credentials (HTTP 401)") {
			t.Fatalf("unexpected error: %v", err)
		}
		if strings.Contains(err.Error(), "test-key") {
			t.Fatalf("error leaked the API key: %v", err)
		}
	})
	t.Run("server error", func(t *testing.T) {
		llm := newFakeLLM(t, "")
		llm.reply = func(w http.ResponseWriter, _ *http.Request, _ chatRequest) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("boom"))
		}
		ag := newTestAgent(t, llm)
		_, err := ag.Propose(context.Background(), "amend last commit")
		if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	t.Run("empty choices", func(t *testing.T) {
		llm := newFakeLLM(t, "")
		llm.reply = func(w http.ResponseWriter, _ *http.Request, _ chatRequest) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[]}`))
		}
		ag := newTestAgent(t, llm)
		_, err := ag.Propose(context.Background(), "amend last commit")
		if err == nil || !strings.Contains(err.Error(), "no choices") {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestProposeEmptyGoal(t *testing.T) {
	llm := newFakeLLM(t, `{"steps":[]}`)
	ag := newTestAgent(t, llm)
	if _, err := ag.Propose(context.Background(), "   "); err == nil {
		t.Fatal("expected empty goal error")
	}
	if llm.calls.Load() != 0 {
		t.Fatal("model must not be called for an empty goal")
	}
}

func TestParseCastResponse(t *testing.T) {
	r, err := parseCastResponse("Here you go:\n```json\n{\"steps\":[{\"argv\":[\"git\",\"status\"],\"explanation\":\"Show status\"}],\"note\":\"\"}\n```\nDone.")
	if err != nil {
		t.Fatalf("parseCastResponse: %v", err)
	}
	if len(r.Steps) != 1 || r.Steps[0].Argv[0] != "git" {
		t.Fatalf("unexpected parse result: %+v", r)
	}
	if _, err := parseCastResponse("no json here"); err == nil {
		t.Fatal("expected error without JSON")
	}
	if _, err := parseCastResponse("{not valid}"); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestProposeWithStubCompleter(t *testing.T) {
	var (
		calls  int
		gotMsg []Message
	)
	stub := completerFunc(func(_ context.Context, messages []Message) (string, error) {
		calls++
		gotMsg = messages
		return `{"steps":[{"argv":["git","status"],"explanation":"Show the working tree status."}],"note":""}`, nil
	})
	store := testbook.BuildStore(t)
	ag := New(store, stub)
	if _, ok := any(stub).(ModelNamer); ok {
		t.Fatal("stub should not implement ModelNamer")
	}
	res, err := ag.Propose(context.Background(), "show git status")
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected one completer call, got %d", calls)
	}
	if len(gotMsg) != 2 || gotMsg[0].Role != "system" || gotMsg[1].Role != "user" {
		t.Fatalf("unexpected messages: %+v", gotMsg)
	}
	if !strings.Contains(gotMsg[1].Content, "Goal: show git status") {
		t.Fatalf("prompt missing goal:\n%s", gotMsg[1].Content)
	}
	if len(res.Proposals) != 1 || strings.Join(res.Proposals[0].Argv, " ") != "git status" {
		t.Fatalf("unexpected proposals: %+v", res.Proposals)
	}
	if res.Model != "" {
		t.Fatalf("stub without ModelNamer should leave model empty, got %q", res.Model)
	}
}

func TestProposeStubCompleterError(t *testing.T) {
	stub := completerFunc(func(context.Context, []Message) (string, error) {
		return "", errors.New("proxy unavailable")
	})
	ag := New(testbook.BuildStore(t), stub)
	_, err := ag.Propose(context.Background(), "amend the last commit")
	if err == nil || !strings.Contains(err.Error(), "proxy unavailable") {
		t.Fatalf("expected wrapped completer error, got %v", err)
	}
}

func TestProposeStubCompleterModelNamer(t *testing.T) {
	stub := namedCompleter{
		model: "proxy-model",
		reply: `{"steps":[],"note":"nothing fits"}`,
	}
	ag := New(testbook.BuildStore(t), stub)
	res, err := ag.Propose(context.Background(), "amend the last commit")
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if res.Model != "proxy-model" || res.Note != "nothing fits" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestClientImplementsCompleterAndModelNamer(t *testing.T) {
	var c *Client = NewClient(providerFor("https://ok.test", "k"))
	var _ Completer = c
	var _ ModelNamer = c
	if c.ModelName() != "test-model" {
		t.Fatalf("unexpected model name: %q", c.ModelName())
	}
	var nilClient *Client
	if nilClient.ModelName() != "" {
		t.Fatalf("nil client model name should be empty")
	}
}

type completerFunc func(ctx context.Context, messages []Message) (string, error)

func (f completerFunc) Complete(ctx context.Context, messages []Message) (string, error) {
	return f(ctx, messages)
}

type namedCompleter struct {
	model string
	reply string
}

func (n namedCompleter) Complete(context.Context, []Message) (string, error) {
	return n.reply, nil
}

func (n namedCompleter) ModelName() string {
	return n.model
}

func TestToRunnerCommands(t *testing.T) {
	proposals := []Proposal{{
		Argv: []string{"git", "push", "--force"}, Explanation: "Force push", EntryID: "git:push", Tool: "git",
		RiskHints: []string{"destructive"}, Destructive: true,
	}}
	cmds := ToRunnerCommands(proposals)
	if len(cmds) != 1 || !cmds[0].Destructive || cmds[0].EntryID != "git:push" || cmds[0].Explanation != "Force push" {
		t.Fatalf("unexpected commands: %+v", cmds)
	}
	cmds[0].Argv[0] = "changed"
	if proposals[0].Argv[0] != "git" {
		t.Fatal("ToRunnerCommands must copy argv")
	}
}
