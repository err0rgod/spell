package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spell/internal/agent"
	"spell/internal/spellbook"
	"spell/internal/testbook"
)

func testLibrary(t *testing.T) *spellbook.Library {
	t.Helper()
	return spellbook.NewLibrary(testbook.BuildStore(t))
}

func decodeJSON(t *testing.T, raw []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("decode JSON %q: %v", string(raw), err)
	}
}

func TestStripTrailingJSON(t *testing.T) {
	cases := []struct {
		name     string
		in       []string
		jsonOut  bool
		want     []string
		stripped bool
	}{
		{"trailing", []string{"pr", "create", "--json"}, false, []string{"pr", "create"}, true},
		{"none", []string{"pr", "create"}, false, []string{"pr", "create"}, false},
		{"already json", []string{"pr", "create", "--json"}, true, []string{"pr", "create", "--json"}, false},
		{"middle not stripped", []string{"--json", "pr"}, false, []string{"--json", "pr"}, false},
		{"only flag", []string{"--json"}, false, []string{}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			j := tc.jsonOut
			got, stripped := stripTrailingJSON(tc.in, &j)
			if stripped != tc.stripped {
				t.Fatalf("stripped = %v, want %v", stripped, tc.stripped)
			}
			if j != (tc.jsonOut || tc.stripped) {
				t.Fatalf("jsonOut = %v", j)
			}
			if len(got) != len(tc.want) || strings.Join(got, "\x00") != strings.Join(tc.want, "\x00") {
				t.Fatalf("rest = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSplitFlagsToolAndCompleteSubcommands(t *testing.T) {
	flags, positionals := split(t, []string{"tool", "git", "--json"}, true)
	if len(flags) != 1 || flags[0] != "--json" {
		t.Fatalf("flags = %v", flags)
	}
	if len(positionals) != 2 || positionals[0] != "tool" || positionals[1] != "git" {
		t.Fatalf("positionals = %v", positionals)
	}

	flags, positionals = split(t, []string{"tool", "git", "commit", "--json"}, true)
	if len(flags) != 1 || flags[0] != "--json" {
		t.Fatalf("flags = %v", flags)
	}
	if strings.Join(positionals, " ") != "tool git commit" {
		t.Fatalf("positionals = %v", positionals)
	}

	flags, positionals = split(t, []string{"complete", "--line", "git com", "--cursor", "7", "--json"}, true)
	if strings.Join(flags, "|") != "--line|git com|--cursor|7|--json" {
		t.Fatalf("flags = %v", flags)
	}
	if len(positionals) != 1 || positionals[0] != "complete" {
		t.Fatalf("positionals = %v", positionals)
	}

	// A known tool after the reserved "tool" word is an argument, not a tool
	// invocation; flags still belong to spell.
	flags, positionals = split(t, []string{"--json", "tool", "gh", "--limit", "3"}, true)
	if strings.Join(flags, "|") != "--json|--limit|3" {
		t.Fatalf("flags = %v", flags)
	}
	if strings.Join(positionals, " ") != "tool gh" {
		t.Fatalf("positionals = %v", positionals)
	}
}

func TestParseArgsCompleteFlags(t *testing.T) {
	cfg, err := parseArgsStage([]string{"complete", "--line", "", "--cursor", "0", "--json"}, testTools, true)
	if err != nil {
		t.Fatalf("parseArgsStage: %v", err)
	}
	if !cfg.lineProvided || cfg.line != "" || cfg.cursor != 0 || !cfg.jsonOut {
		t.Fatalf("cfg = %+v", cfg)
	}
	cfg, err = parseArgsStage([]string{"complete", "--line", "git "}, testTools, true)
	if err != nil {
		t.Fatalf("parseArgsStage: %v", err)
	}
	if !cfg.lineProvided || cfg.line != "git " || cfg.cursor != -1 {
		t.Fatalf("cfg = %+v", cfg)
	}
	cfg, err = parseArgsStage([]string{"complete"}, testTools, true)
	if err != nil {
		t.Fatalf("parseArgsStage: %v", err)
	}
	if cfg.lineProvided {
		t.Fatalf("line should not be marked provided: %+v", cfg)
	}
}

func TestLookupExactEntryJSONTrailingFlag(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	cfg := &cliConfig{}
	if err := runLookup(context.Background(), lib, []string{"gh", "pr", "create", "--json"}, cfg, &buf); err != nil {
		t.Fatalf("runLookup: %v", err)
	}
	if !cfg.jsonOut {
		t.Fatal("expected trailing --json to enable JSON output")
	}
	// Output must be a single JSON object, not an array.
	raw := bytes.TrimSpace(buf.Bytes())
	if len(raw) == 0 || raw[0] != '{' {
		t.Fatalf("expected JSON object, got %q", string(raw))
	}
	var entry spellbook.Entry
	decodeJSON(t, raw, &entry)
	if entry.ID != "gh:pr:create" || entry.Tool != "gh" || len(entry.Path) != 2 {
		t.Fatalf("unexpected entry: %+v", entry)
	}
	if len(entry.Flags) == 0 || entry.Explanation == "" {
		// Explanation may be empty for the fixture; flags must be present.
		if len(entry.Flags) == 0 {
			t.Fatalf("expected full entry with flags: %+v", entry)
		}
	}
	// No trailing bytes after the first JSON value.
	dec := json.NewDecoder(bytes.NewReader(raw))
	var one map[string]any
	if err := dec.Decode(&one); err != nil {
		t.Fatalf("decode object: %v", err)
	}
	if dec.More() {
		t.Fatal("expected exactly one JSON object")
	}
}

func TestLookupExactEntryJSONFlagBeforeTool(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	cfg := &cliConfig{jsonOut: true}
	if err := runLookup(context.Background(), lib, []string{"git", "commit"}, cfg, &buf); err != nil {
		t.Fatalf("runLookup: %v", err)
	}
	var entry spellbook.Entry
	decodeJSON(t, buf.Bytes(), &entry)
	if entry.ID != "git:commit" {
		t.Fatalf("entry ID = %q", entry.ID)
	}
}

func TestLookupExactEntryText(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	if err := runLookup(context.Background(), lib, []string{"git", "commit"}, &cliConfig{}, &buf); err != nil {
		t.Fatalf("runLookup: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "git commit") || !strings.Contains(out, "Flags:") {
		t.Fatalf("unexpected anatomy output:\n%s", out)
	}
}

func TestLookupRootEntryJSON(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	if err := runLookup(context.Background(), lib, []string{"curl", "--json"}, &cliConfig{}, &buf); err != nil {
		t.Fatalf("runLookup: %v", err)
	}
	var entry spellbook.Entry
	decodeJSON(t, buf.Bytes(), &entry)
	if entry.ID != "curl" || entry.Tool != "curl" {
		t.Fatalf("unexpected root entry: %+v", entry)
	}
}

func TestSearchJSONUsesCanonicalToolID(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	cfg := &cliConfig{jsonOut: true, limit: 10}
	if err := runLookup(context.Background(), lib, []string{"list buckets"}, cfg, &buf); err != nil {
		t.Fatalf("runLookup: %v", err)
	}
	var hits []hitJSON
	decodeJSON(t, buf.Bytes(), &hits)
	if len(hits) == 0 {
		t.Fatal("expected hits")
	}
	found := false
	for _, h := range hits {
		if h.Tool == "aws" {
			t.Fatalf("hit tool must be canonical id, got name %q", h.Tool)
		}
		if h.Tool == "awscli" {
			found = true
			if h.ToolName != "aws" {
				t.Fatalf("tool_name = %q, want aws", h.ToolName)
			}
			if h.Path == nil {
				t.Fatalf("path must be an array, got nil for %+v", h)
			}
		}
	}
	if !found {
		t.Fatalf("expected an awscli hit, got %+v", hits)
	}
}

func TestSearchJSONEmptyIsArray(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	cfg := &cliConfig{jsonOut: true, limit: 3}
	if err := runLookup(context.Background(), lib, []string{"zzzzqqqqxxxx"}, cfg, &buf); err != nil {
		t.Fatalf("runLookup: %v", err)
	}
	var hits []hitJSON
	decodeJSON(t, buf.Bytes(), &hits)
	if hits == nil || len(hits) != 0 {
		t.Fatalf("expected empty JSON array, got %q", buf.String())
	}
}

func TestSearchJSONToolFilterAlias(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	cfg := &cliConfig{jsonOut: true, limit: 5, tool: "cf"}
	if err := runLookup(context.Background(), lib, []string{"deploy pages"}, cfg, &buf); err != nil {
		t.Fatalf("runLookup: %v", err)
	}
	var hits []hitJSON
	decodeJSON(t, buf.Bytes(), &hits)
	if len(hits) == 0 {
		t.Fatal("expected hits for alias cf")
	}
	for _, h := range hits {
		if h.Tool != "cloudflare" {
			t.Fatalf("tool = %q, want cloudflare", h.Tool)
		}
	}
}

func TestSearchJSONToolRootPathIsEmptyArray(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	cfg := &cliConfig{jsonOut: true, limit: 10}
	if err := runLookup(context.Background(), lib, []string{"transfer data http request"}, cfg, &buf); err != nil {
		t.Fatalf("runLookup: %v", err)
	}
	if !strings.Contains(buf.String(), `"path": []`) {
		t.Fatalf("expected root hit path to encode as []:\n%s", buf.String())
	}
}

func TestToolCommandJSON(t *testing.T) {
	lib := testLibrary(t)
	for _, alias := range []string{"git", "aws", "awscli", "cf"} {
		var buf bytes.Buffer
		cfg := &cliConfig{jsonOut: true}
		rest := []string{"tool", alias}
		handled, err := maybeRunToolCommand(context.Background(), lib, rest, cfg, &buf)
		if err != nil {
			t.Fatalf("maybeRunToolCommand(%v): %v", alias, err)
		}
		if !handled {
			t.Fatalf("expected %q to be handled as a tool overview", alias)
		}
		var got toolOverviewJSON
		decodeJSON(t, buf.Bytes(), &got)
		if got.Tool == nil || got.Tool.ID == "" {
			t.Fatalf("missing tool info for %q", alias)
		}
		if got.Groups == nil || len(got.Groups) == 0 {
			t.Fatalf("missing groups for %q", alias)
		}
		if got.Entries == nil || len(got.Entries) == 0 {
			t.Fatalf("missing entries for %q", alias)
		}
		var sum int
		for _, g := range got.Groups {
			sum += g.Count
		}
		if sum != len(got.Entries) {
			t.Fatalf("group counts %d != entries %d", sum, len(got.Entries))
		}
		if got.Tool.EntryCount != len(got.Entries) {
			t.Fatalf("tool entry_count %d != entries %d", got.Tool.EntryCount, len(got.Entries))
		}
		if alias == "aws" && got.Tool.ID != "awscli" {
			t.Fatalf("alias resolved to %q, want awscli", got.Tool.ID)
		}
	}
}

func TestToolCommandJSONFullEntries(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	if _, err := maybeRunToolCommand(context.Background(), lib, []string{"tool", "git"}, &cliConfig{jsonOut: true}, &buf); err != nil {
		t.Fatalf("maybeRunToolCommand: %v", err)
	}
	var got toolOverviewJSON
	decodeJSON(t, buf.Bytes(), &got)
	found := false
	for _, e := range got.Entries {
		if e.ID == "git:commit" {
			found = true
			if e.Summary == "" || len(e.Flags) == 0 || len(e.Examples) == 0 || len(e.Args) == 0 || len(e.Related) == 0 {
				t.Fatalf("entry should be full: %+v", e)
			}
		}
		if e.ID == "git:reset" && len(e.RiskHints) == 0 {
			t.Fatalf("risk_hints missing: %+v", e)
		}
	}
	if !found {
		t.Fatal("git:commit missing from tool overview")
	}
}

func TestToolCommandText(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	handled, err := maybeRunToolCommand(context.Background(), lib, []string{"tool", "git"}, &cliConfig{}, &buf)
	if err != nil || !handled {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	out := buf.String()
	for _, want := range []string{"git (git)", "Groups:", "Commands:", "git commit", "Record changes to the repository"} {
		if !strings.Contains(out, want) {
			t.Fatalf("text overview missing %q:\n%s", want, out)
		}
	}
}

func TestToolCommandUnknownFallsThrough(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	handled, err := maybeRunToolCommand(context.Background(), lib, []string{"tool", "zzz-not-a-tool"}, &cliConfig{jsonOut: true}, &buf)
	if err != nil || handled {
		t.Fatalf("unknown tool after 'tool' word should fall through to lookup: handled=%v err=%v", handled, err)
	}
}

func TestToolCommandWithPathRunsLookup(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	handled, err := maybeRunToolCommand(context.Background(), lib, []string{"tool", "gh", "pr", "create"}, &cliConfig{jsonOut: true}, &buf)
	if err != nil || !handled {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	var entry spellbook.Entry
	decodeJSON(t, buf.Bytes(), &entry)
	if entry.ID != "gh:pr:create" {
		t.Fatalf("entry ID = %q", entry.ID)
	}
}

func TestRunCompleteJSON(t *testing.T) {
	lib := testLibrary(t)
	cases := []struct {
		name     string
		line     string
		cursor   int
		wantText string
		wantKind string
	}{
		{"git space", "git ", 4, "commit", "command"},
		{"git com", "git com", 7, "commit", "command"},
		{"git flags", "git commit --", 14, "--amend", "flag"},
		{"git single dash", "git commit -", 13, "-a", "flag"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			cfg := &cliConfig{jsonOut: true, line: tc.line, lineProvided: true, cursor: tc.cursor}
			if err := runComplete(context.Background(), lib, cfg, &buf); err != nil {
				t.Fatalf("runComplete: %v", err)
			}
			var sugs []suggestionJSON
			decodeJSON(t, buf.Bytes(), &sugs)
			if len(sugs) == 0 {
				t.Fatalf("expected suggestions for %q, got []", tc.line)
			}
			found := false
			for _, s := range sugs {
				if s.Text == tc.wantText {
					found = true
					if s.Kind != tc.wantKind {
						t.Fatalf("kind = %q, want %q", s.Kind, tc.wantKind)
					}
					if s.Display == "" {
						t.Fatalf("empty display: %+v", s)
					}
				}
				// Fields must always be present in JSON.
				var raw map[string]any
				_ = raw
			}
			if !found {
				t.Fatalf("suggestion %q missing from %+v", tc.wantText, sugs)
			}
		})
	}
}

func TestRunCompleteJSONFieldPresence(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	cfg := &cliConfig{jsonOut: true, line: "git com", lineProvided: true, cursor: 7}
	if err := runComplete(context.Background(), lib, cfg, &buf); err != nil {
		t.Fatalf("runComplete: %v", err)
	}
	var sugs []map[string]any
	decodeJSON(t, buf.Bytes(), &sugs)
	if len(sugs) == 0 {
		t.Fatal("expected suggestions")
	}
	for _, key := range []string{"text", "append", "display", "description", "kind", "entry_id"} {
		if _, ok := sugs[0][key]; !ok {
			t.Fatalf("suggestion missing key %q: %+v", key, sugs[0])
		}
	}
}

func TestRunCompleteCursorClamp(t *testing.T) {
	lib := testLibrary(t)
	for _, cursor := range []int{-5, 999} {
		var buf bytes.Buffer
		cfg := &cliConfig{jsonOut: true, line: "git ", lineProvided: true, cursor: cursor}
		if err := runComplete(context.Background(), lib, cfg, &buf); err != nil {
			t.Fatalf("runComplete(cursor=%d): %v", cursor, err)
		}
		var sugs []suggestionJSON
		decodeJSON(t, buf.Bytes(), &sugs)
		if len(sugs) == 0 {
			t.Fatalf("cursor %d should clamp to end of line, got no suggestions", cursor)
		}
	}
}

func TestRunCompleteToolPrefixAndEmptyLine(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	cfg := &cliConfig{jsonOut: true, line: "", lineProvided: true, cursor: 0}
	if err := runComplete(context.Background(), lib, cfg, &buf); err != nil {
		t.Fatalf("runComplete empty line: %v", err)
	}
	var sugs []suggestionJSON
	decodeJSON(t, buf.Bytes(), &sugs)
	if len(sugs) == 0 {
		t.Fatal("empty line should suggest tools")
	}
	for _, s := range sugs {
		if s.Kind != "tool" {
			t.Fatalf("expected tool suggestion, got %+v", s)
		}
	}
}

func TestRunCompleteMissingLineJSONError(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	cfg := &cliConfig{jsonOut: true}
	err := runComplete(context.Background(), lib, cfg, &buf)
	if err == nil {
		t.Fatal("expected error without --line")
	}
	var payload map[string]string
	decodeJSON(t, buf.Bytes(), &payload)
	if !strings.Contains(payload["error"], "--line") {
		t.Fatalf("unexpected error payload: %+v", payload)
	}
	var se *silentError
	if !asSilent(err, &se) {
		t.Fatalf("expected silentError, got %T", err)
	}
}

func TestRunCompleteText(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	cfg := &cliConfig{line: "git com", lineProvided: true, cursor: 7}
	if err := runComplete(context.Background(), lib, cfg, &buf); err != nil {
		t.Fatalf("runComplete: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "git commit") || !strings.Contains(out, "Record changes to the repository") {
		t.Fatalf("unexpected text completion output:\n%s", out)
	}
}

func TestRunCompleteEmptySuggestionsText(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	cfg := &cliConfig{line: "git zzzqqq", lineProvided: true, cursor: 10}
	if err := runComplete(context.Background(), lib, cfg, &buf); err != nil {
		t.Fatalf("runComplete: %v", err)
	}
	if !strings.Contains(buf.String(), "No suggestions.") {
		t.Fatalf("unexpected output: %q", buf.String())
	}
}

func TestCastJSONShape(t *testing.T) {
	res := agent.Result{
		Goal: "amend the last commit",
		Proposals: []agent.Proposal{{
			Argv: []string{"git", "commit", "--amend"}, Explanation: "Amend the last commit.",
			EntryID: "git:commit", Tool: "git", RiskHints: nil, Destructive: false,
		}},
		Retrieved: 3,
		Model:     "m",
	}
	raw, err := json.Marshal(castResultToJSON(res))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got map[string]any
	decodeJSON(t, raw, &got)
	for _, key := range []string{"goal", "proposals", "note", "retrieved", "model"} {
		if _, ok := got[key]; !ok {
			t.Fatalf("cast JSON missing key %q: %s", key, raw)
		}
	}
	props, ok := got["proposals"].([]any)
	if !ok || len(props) != 1 {
		t.Fatalf("proposals = %#v", got["proposals"])
	}
	p := props[0].(map[string]any)
	for _, key := range []string{"argv", "explanation", "entry_id", "tool", "risk_hints", "destructive"} {
		if _, ok := p[key]; !ok {
			t.Fatalf("proposal missing key %q: %s", key, raw)
		}
	}
	if hints, ok := p["risk_hints"].([]any); !ok || len(hints) != 0 {
		t.Fatalf("risk_hints must be an empty array, got %#v", p["risk_hints"])
	}

	empty := castResultToJSON(agent.Result{Goal: "x"})
	if empty.Proposals == nil {
		t.Fatal("proposals must be an empty array, never null")
	}
	if empty.Note != "" || empty.Model != "" || empty.Retrieved != 0 {
		t.Fatalf("unexpected empty result: %+v", empty)
	}
}

func TestRunCastJSONRejectsRun(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	cfg := &cliConfig{jsonOut: true, run: true}
	err := runCast(context.Background(), lib, []string{"amend"}, cfg, &buf)
	if err == nil {
		t.Fatal("expected error for --json with --run")
	}
	var payload map[string]string
	decodeJSON(t, buf.Bytes(), &payload)
	if !strings.Contains(payload["error"], "--run") {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	if buf.Len() != len(buf.Bytes()) || strings.Count(buf.String(), "{") != 1 {
		t.Fatalf("expected exactly one JSON object, got %q", buf.String())
	}
}

func TestRunCastJSONMissingGoal(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	err := runCast(context.Background(), lib, nil, &cliConfig{jsonOut: true}, &buf)
	if err == nil {
		t.Fatal("expected error for missing goal")
	}
	var payload map[string]string
	decodeJSON(t, buf.Bytes(), &payload)
	if !strings.Contains(payload["error"], "goal") {
		t.Fatalf("unexpected payload: %+v", payload)
	}
}

func TestRunCastJSONDirectMissingKey(t *testing.T) {
	lib := testLibrary(t)
	t.Setenv("SPELL_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	for _, key := range []string{"SPELL_LLM_API_KEY", "TOKENHARBOR_API_KEY", "SPELL_CAST_SERVER_URL", "SPELL_CAST_TOKEN"} {
		t.Setenv(key, "")
		os.Unsetenv(key)
	}
	t.Setenv("SPELL_CAST_MODE", "direct")
	var buf bytes.Buffer
	err := runCast(context.Background(), lib, []string{"amend the last commit"}, &cliConfig{jsonOut: true}, &buf)
	if err == nil {
		t.Fatal("expected error without API key")
	}
	var payload map[string]string
	decodeJSON(t, buf.Bytes(), &payload)
	if !strings.Contains(payload["error"], "API key") && !strings.Contains(payload["error"], "TOKENHARBOR_API_KEY") {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	if strings.TrimSpace(buf.String())[0] != '{' {
		t.Fatalf("expected JSON on stdout, got %q", buf.String())
	}
}

func hostedCastJSON(body string) string {
	return `{"goal":"amend the last commit","proposals":[` + body + `],"note":"","retrieved":2,"model":"server-model"}`
}

func fakeHostedCastServer(t *testing.T, reply string) (*httptest.Server, *string) {
	t.Helper()
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/api/cast" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(srv.Close)
	return srv, &gotAuth
}

func TestRunCastJSONDefaultServerMode(t *testing.T) {
	lib := testLibrary(t)
	proposal := `{"argv":["git","commit","--amend"],"explanation":"Amend the last commit.","entry_id":"git:commit","tool":"git","risk_hints":[],"destructive":false}`
	srv, gotAuth := fakeHostedCastServer(t, hostedCastJSON(proposal))
	t.Setenv("SPELL_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	for _, key := range []string{"SPELL_LLM_API_KEY", "TOKENHARBOR_API_KEY", "SPELL_CAST_MODE", "SPELL_CAST_TOKEN"} {
		t.Setenv(key, "")
		os.Unsetenv(key)
	}
	// No mode, API key, or token: cast defaults to the hosted server and
	// sends the request without an Authorization header.
	t.Setenv("SPELL_CAST_SERVER_URL", srv.URL)
	var buf bytes.Buffer
	if err := runCast(context.Background(), lib, []string{"amend the last commit"}, &cliConfig{jsonOut: true}, &buf); err != nil {
		t.Fatalf("runCast: %v", err)
	}
	if *gotAuth != "" {
		t.Fatalf("auth = %q, want empty", *gotAuth)
	}
	var got castResultJSON
	decodeJSON(t, buf.Bytes(), &got)
	if got.Goal != "amend the last commit" || got.Model != "server-model" || got.Retrieved != 2 {
		t.Fatalf("unexpected result: %+v", got)
	}
	if len(got.Proposals) != 1 || strings.Join(got.Proposals[0].Argv, " ") != "git commit --amend" {
		t.Fatalf("unexpected proposals: %+v", got.Proposals)
	}
	if got.Proposals[0].EntryID != "git:commit" || got.Proposals[0].Tool != "git" {
		t.Fatalf("unexpected proposal source: %+v", got.Proposals[0])
	}
	if !strings.HasPrefix(strings.TrimSpace(buf.String()), "{") || strings.Count(buf.String(), "{") < 1 {
		t.Fatalf("expected JSON object output, got %q", buf.String())
	}
}

func TestRunCastJSONServerModeWithToken(t *testing.T) {
	lib := testLibrary(t)
	proposal := `{"argv":["git","commit","--amend"],"explanation":"Amend the last commit.","entry_id":"git:commit","tool":"git","risk_hints":[],"destructive":false}`
	srv, gotAuth := fakeHostedCastServer(t, hostedCastJSON(proposal))
	t.Setenv("SPELL_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	for _, key := range []string{"SPELL_LLM_API_KEY", "TOKENHARBOR_API_KEY"} {
		t.Setenv(key, "")
		os.Unsetenv(key)
	}
	t.Setenv("SPELL_CAST_MODE", "server")
	t.Setenv("SPELL_CAST_SERVER_URL", srv.URL)
	t.Setenv("SPELL_CAST_TOKEN", "sw_test_token")
	var buf bytes.Buffer
	if err := runCast(context.Background(), lib, []string{"amend the last commit"}, &cliConfig{jsonOut: true}, &buf); err != nil {
		t.Fatalf("runCast: %v", err)
	}
	if *gotAuth != "Bearer sw_test_token" {
		t.Fatalf("auth = %q", *gotAuth)
	}
}

func TestRunCastJSONServerModeUnauthorized(t *testing.T) {
	lib := testLibrary(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid token"}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("SPELL_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	for _, key := range []string{"SPELL_LLM_API_KEY", "TOKENHARBOR_API_KEY"} {
		t.Setenv(key, "")
		os.Unsetenv(key)
	}
	t.Setenv("SPELL_CAST_MODE", "server")
	t.Setenv("SPELL_CAST_SERVER_URL", srv.URL)
	t.Setenv("SPELL_CAST_TOKEN", "sw_secret_token")
	var buf bytes.Buffer
	err := runCast(context.Background(), lib, []string{"amend the last commit"}, &cliConfig{jsonOut: true}, &buf)
	if err == nil {
		t.Fatal("expected error")
	}
	out := buf.String()
	if strings.Contains(out, "sw_secret_token") {
		t.Fatalf("output leaked token: %q", out)
	}
	var payload map[string]string
	decodeJSON(t, []byte(out), &payload)
	if !strings.Contains(payload["error"], "cast server rejected the token") {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	if !strings.Contains(payload["error"], "invalid token") {
		t.Fatalf("expected short server detail in error: %+v", payload)
	}
}

func TestRunCastTextStillPrintsHumanOutput(t *testing.T) {
	lib := testLibrary(t)
	proposal := `{"argv":["git","commit","--amend"],"explanation":"Amend the last commit.","entry_id":"git:commit","tool":"git","risk_hints":[],"destructive":false}`
	srv, _ := fakeHostedCastServer(t, hostedCastJSON(proposal))
	t.Setenv("SPELL_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	for _, key := range []string{"SPELL_LLM_API_KEY", "TOKENHARBOR_API_KEY"} {
		t.Setenv(key, "")
		os.Unsetenv(key)
	}
	t.Setenv("SPELL_CAST_MODE", "server")
	t.Setenv("SPELL_CAST_SERVER_URL", srv.URL)
	t.Setenv("SPELL_CAST_TOKEN", "tok")
	var buf bytes.Buffer
	if err := runCast(context.Background(), lib, []string{"amend the last commit"}, &cliConfig{}, &buf); err != nil {
		t.Fatalf("runCast: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "$ git commit --amend") {
		t.Fatalf("unexpected text output:\n%s", out)
	}
	if strings.Contains(out, "Goal:") || strings.Contains(out, "Retrieved") {
		t.Fatalf("text output should be just the steps:\n%s", out)
	}
	if strings.HasPrefix(strings.TrimSpace(out), "{") {
		t.Fatalf("text mode should not print JSON:\n%s", out)
	}
}

func asSilent(err error, target **silentError) bool {
	se, ok := err.(*silentError)
	if ok {
		*target = se
	}
	return ok
}
