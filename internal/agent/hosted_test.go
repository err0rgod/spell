package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestServerCastClientSuccess(t *testing.T) {
	var gotPath, gotMethod, gotAuth string
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		writeCastJSON(w, http.StatusOK, map[string]any{
			"goal": "undo last commit",
			"proposals": []map[string]any{{
				"argv":        []string{"git", "commit", "--amend"},
				"explanation": "Amend the last commit.",
				"entry_id":    "git:commit",
				"tool":        "git",
				"risk_hints":  []string{},
				"destructive": false,
			}},
			"note":      "",
			"retrieved": 3,
			"model":     "server-model",
		})
	}))
	t.Cleanup(srv.Close)

	client := NewServerCastClient(srv.URL+"/", "sw_secret_token", 5*time.Second)
	result, err := client.Cast(context.Background(), " undo last commit ")
	if err != nil {
		t.Fatalf("Cast: %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/api/cast" {
		t.Fatalf("unexpected request %s %s", gotMethod, gotPath)
	}
	if gotAuth != "Bearer sw_secret_token" {
		t.Fatalf("auth header = %q", gotAuth)
	}
	if gotBody["goal"] != "undo last commit" {
		t.Fatalf("goal body = %q", gotBody["goal"])
	}
	if result.Goal != "undo last commit" || result.Model != "server-model" || result.Retrieved != 3 {
		t.Fatalf("unexpected result: %+v", result)
	}
	if len(result.Proposals) != 1 || strings.Join(result.Proposals[0].Argv, " ") != "git commit --amend" {
		t.Fatalf("unexpected proposals: %+v", result.Proposals)
	}
	if result.Proposals[0].EntryID != "git:commit" || result.Proposals[0].Tool != "git" {
		t.Fatalf("unexpected proposal source: %+v", result.Proposals[0])
	}
}

func TestServerCastClientEmptyTokenSendsNoAuthorization(t *testing.T) {
	var gotAuth string
	var sawHeader bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, sawHeader = r.Header["Authorization"]
		writeCastJSON(w, http.StatusOK, map[string]any{"goal": "undo", "proposals": []any{}})
	}))
	t.Cleanup(srv.Close)
	client := NewServerCastClient(srv.URL, "", 5*time.Second)
	result, err := client.Cast(context.Background(), "undo")
	if err != nil {
		t.Fatalf("Cast: %v", err)
	}
	if sawHeader || gotAuth != "" {
		t.Fatalf("empty token should not send Authorization, got %q", gotAuth)
	}
	if result.Proposals == nil || len(result.Proposals) != 0 {
		t.Fatalf("proposals should be an empty non-nil slice: %#v", result.Proposals)
	}
}

func TestServerCastClientErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		token  string
		want   []string
		deny   []string
	}{
		{"unauthorized", http.StatusUnauthorized, `{"error":"invalid token"}`, "sw_secret_token", []string{"cast server rejected the token", "invalid token"}, []string{"sw_secret_token"}},
		{"forbidden", http.StatusForbidden, `{"error":"web cast is disabled on this server"}`, "", []string{"cast server refused the request", "web cast is disabled"}, nil},
		{"rate limited", http.StatusTooManyRequests, `{"error":"rate limit exceeded"}`, "", []string{"cast server rate limited the request", "rate limit exceeded"}, nil},
		{"unavailable", http.StatusServiceUnavailable, `{"error":"cast is unavailable"}`, "", []string{"cast server returned HTTP 503", "cast is unavailable"}, nil},
		{"token echoed", http.StatusUnauthorized, `{"error":"token sw_secret_token bad"}`, "sw_secret_token", []string{"cast server rejected the token", "[redacted]"}, []string{"sw_secret_token"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)
			client := NewServerCastClient(srv.URL, tc.token, 5*time.Second)
			_, err := client.Cast(context.Background(), "undo")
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

func TestServerCastClientRejectsMalformedResponses(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"not json", "not json", "decode cast server response"},
		{"empty proposal", `{"proposals":[{"argv":[]}]}`, "empty command"},
		{"empty argument", `{"proposals":[{"argv":["git",""]}]}`, "empty argument"},
		{"too many proposals", `{"proposals":[` + strings.TrimSuffix(strings.Repeat(`{"argv":["git"]},`, maxHostedProposals+1), ",") + `]}`, "too many proposals"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)
			client := NewServerCastClient(srv.URL, "", 5*time.Second)
			_, err := client.Cast(context.Background(), "undo")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestServerCastClientOversizedResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(strings.Repeat("a", maxServerResponseBytes+64)))
	}))
	t.Cleanup(srv.Close)
	client := NewServerCastClient(srv.URL, "", 5*time.Second)
	_, err := client.Cast(context.Background(), "undo")
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("error = %v", err)
	}
}

func TestServerCastClientValidationErrors(t *testing.T) {
	client := NewServerCastClient("https://example.test", "", time.Second)
	if _, err := client.Cast(context.Background(), "  "); err == nil || !strings.Contains(err.Error(), "goal is empty") {
		t.Fatalf("empty goal error = %v", err)
	}
	if _, err := NewServerCastClient("", "", time.Second).Cast(context.Background(), "undo"); err == nil || !strings.Contains(err.Error(), "server URL is empty") {
		t.Fatalf("empty URL error = %v", err)
	}
	var nilClient *ServerCastClient
	if _, err := nilClient.Cast(context.Background(), "undo"); err == nil || !strings.Contains(err.Error(), "nil hosted cast client") {
		t.Fatalf("nil client error = %v", err)
	}
}

func writeCastJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
