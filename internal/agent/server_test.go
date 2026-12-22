package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"spell/internal/config"
	"spell/internal/testbook"
)

type capturedCastRequest struct {
	path   string
	auth   string
	body   serverCastRequest
	method string
}

func newCastProxy(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, *capturedCastRequest) {
	t.Helper()
	cap := &capturedCastRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cap.path = r.URL.Path
		cap.method = r.Method
		cap.auth = r.Header.Get("Authorization")
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&cap.body)
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

func writeCastJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func TestServerClientSuccessAndRoundTrip(t *testing.T) {
	srv, cap := newCastProxy(t, func(w http.ResponseWriter, r *http.Request) {
		writeCastJSON(w, http.StatusOK, map[string]string{"content": `{"steps":[],"note":"ok"}`, "model": "server-model"})
	})
	client := NewServerClient(srv.URL, "sw_secret_token", 5*time.Second)
	messages := []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "Goal: amend last commit\n\nSpellbook entries:\n[git:commit]"}}
	content, err := client.Complete(context.Background(), messages)
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if content != `{"steps":[],"note":"ok"}` {
		t.Fatalf("content = %q", content)
	}
	if client.ModelName() != "server-model" {
		t.Fatalf("model = %q", client.ModelName())
	}
	if cap.method != http.MethodPost || cap.path != "/v1/cast" {
		t.Fatalf("unexpected request %s %s", cap.method, cap.path)
	}
	if cap.auth != "Bearer sw_secret_token" {
		t.Fatalf("unexpected auth header %q", cap.auth)
	}
	if cap.body.Goal != "amend last commit" {
		t.Fatalf("goal = %q", cap.body.Goal)
	}
	if len(cap.body.Messages) != 2 || cap.body.Messages[0].Role != "system" || cap.body.Messages[1].Content != messages[1].Content {
		t.Fatalf("messages not round-tripped: %+v", cap.body.Messages)
	}
}

func TestServerClientEmptyTokenSendsNoAuthorization(t *testing.T) {
	var gotAuth string
	var sawHeader bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, sawHeader = r.Header["Authorization"]
		writeCastJSON(w, http.StatusOK, map[string]string{"content": "ok", "model": "m"})
	}))
	t.Cleanup(srv.Close)
	client := NewServerClient(srv.URL, "", 5*time.Second)
	if _, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "Goal: x"}}); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if sawHeader || gotAuth != "" {
		t.Fatalf("empty token should not send Authorization, got %q", gotAuth)
	}
}

func TestServerClientErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		token  string
		want   []string
		deny   []string
	}{
		{"unauthorized plain", http.StatusUnauthorized, `{"error":"invalid token"}`, "sw_secret_token", []string{"cast server rejected the token", "invalid token"}, []string{"sw_secret_token"}},
		{"unauthorized no detail", http.StatusUnauthorized, `not json`, "sw_secret_token", []string{"cast server rejected the token"}, []string{"sw_secret_token"}},
		{"forbidden", http.StatusForbidden, `{"error":"quota exceeded"}`, "sw_secret_token", []string{"cast server refused the request", "quota exceeded"}, []string{"sw_secret_token"}},
		{"rate limited", http.StatusTooManyRequests, `{"error":"slow down"}`, "sw_secret_token", []string{"cast server rate limited the request", "slow down"}, []string{"sw_secret_token"}},
		{"bad request", http.StatusBadRequest, `{"error":"goal is required"}`, "sw_secret_token", []string{"cast server returned HTTP 400", "goal is required"}, nil},
		{"provider failure", http.StatusBadGateway, `{"error":{"message":"upstream failed"}}`, "sw_secret_token", []string{"cast server returned HTTP 502", "upstream failed"}, nil},
		{"too large status", http.StatusRequestEntityTooLarge, `{"error":"body too large"}`, "sw_secret_token", []string{"cast server returned HTTP 413", "body too large"}, nil},
		{"token echoed in detail is redacted", http.StatusUnauthorized, `{"error":"token sw_secret_token is not valid"}`, "sw_secret_token", []string{"cast server rejected the token", "[redacted]"}, []string{"sw_secret_token"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newCastProxy(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			client := NewServerClient(srv.URL, tc.token, 5*time.Second)
			_, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "Goal: x"}})
			if err == nil {
				t.Fatal("expected error")
			}
			msg := err.Error()
			for _, sub := range tc.want {
				if !strings.Contains(msg, sub) {
					t.Errorf("error %q missing %q", msg, sub)
				}
			}
			for _, sub := range tc.deny {
				if strings.Contains(msg, sub) {
					t.Errorf("error %q must not contain %q", msg, sub)
				}
			}
		})
	}
}

func TestServerClientOversizedResponse(t *testing.T) {
	srv, _ := newCastProxy(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		big := strings.Repeat("a", maxServerResponseBytes+64)
		_, _ = w.Write([]byte(`{"content":"` + big + `","model":"m"}`))
	})
	client := NewServerClient(srv.URL, "tok", 5*time.Second)
	_, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "Goal: x"}})
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("expected too-large error, got %v", err)
	}
}

func TestServerClientTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	client := NewServerClient(srv.URL, "tok", 150*time.Millisecond)
	start := time.Now()
	_, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "Goal: x"}})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("timeout took too long: %s", time.Since(start))
	}
}

func TestServerClientEmptyResponseAndModel(t *testing.T) {
	srv, _ := newCastProxy(t, func(w http.ResponseWriter, _ *http.Request) {
		writeCastJSON(w, http.StatusOK, map[string]string{"content": "   ", "model": "m"})
	})
	client := NewServerClient(srv.URL, "tok", 5*time.Second)
	_, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "Goal: x"}})
	if err == nil || !strings.Contains(err.Error(), "empty response") {
		t.Fatalf("expected empty response error, got %v", err)
	}
}

func TestServerClientImplementsCompleterModelNamerGoalCompleter(t *testing.T) {
	var c *ServerClient = NewServerClient("https://cast.test", "tok", time.Second)
	var _ Completer = c
	var _ ModelNamer = c
	var _ GoalCompleter = c
	var nilClient *ServerClient
	if nilClient.ModelName() != "" {
		t.Fatal("nil server client model name should be empty")
	}
}

func TestProposeWithServerClient(t *testing.T) {
	srv, cap := newCastProxy(t, func(w http.ResponseWriter, _ *http.Request) {
		writeCastJSON(w, http.StatusOK, map[string]string{
			"content": `{"steps":[{"argv":["git","commit","--amend"],"explanation":"Amend the last commit."}],"note":""}`,
			"model":   "proxy-model",
		})
	})
	client := NewServerClient(srv.URL, "sw_tok", 5*time.Second)
	ag := New(testbook.BuildStore(t), client)
	res, err := ag.Propose(context.Background(), "amend the last commit")
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if cap.body.Goal != "amend the last commit" {
		t.Fatalf("server goal = %q", cap.body.Goal)
	}
	if len(res.Proposals) != 1 || res.Proposals[0].EntryID != "git:commit" {
		t.Fatalf("unexpected proposals: %+v", res.Proposals)
	}
	if res.Model != "proxy-model" {
		t.Fatalf("model = %q", res.Model)
	}
	if cap.auth != "Bearer sw_tok" {
		t.Fatalf("auth = %q", cap.auth)
	}
}

func TestProposeServerClientUnauthorized(t *testing.T) {
	srv, _ := newCastProxy(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unknown token"}`))
	})
	client := NewServerClient(srv.URL, "sw_tok", 5*time.Second)
	ag := New(testbook.BuildStore(t), client)
	_, err := ag.Propose(context.Background(), "amend the last commit")
	if err == nil || !strings.Contains(err.Error(), "cast server rejected the token") {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(err.Error(), "sw_tok") {
		t.Fatalf("error leaked token: %v", err)
	}
}

func TestServerClientFromConfigProvider(t *testing.T) {
	p := config.Provider{Mode: config.ModeServer, ServerURL: "http://127.0.0.1:1/", ServerToken: "tok", TimeoutSec: 1}
	if p.ResolvedMode() != config.ModeServer {
		t.Fatalf("mode = %q", p.ResolvedMode())
	}
	c := NewServerClient(p.ServerURL, p.ServerToken, p.Timeout())
	if c.baseURL != "http://127.0.0.1:1" {
		t.Fatalf("baseURL = %q", c.baseURL)
	}
	if _, err := c.Complete(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "no messages") {
		t.Fatalf("expected no messages error, got %v", err)
	}
	var nilClient *ServerClient
	if _, err := nilClient.Complete(context.Background(), []Message{{Role: "user"}}); err == nil {
		t.Fatal("expected nil client error")
	}
}
