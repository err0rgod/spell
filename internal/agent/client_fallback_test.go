package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"spell/internal/config"
)

type recordedChat struct {
	Model string `json:"model"`
}

func fallbackTestProvider(baseURL, primary, fallback string) config.Provider {
	return config.Provider{
		Name:          "test",
		Mode:          config.ModeDirect,
		BaseURL:       baseURL,
		Model:         primary,
		FallbackModel: fallback,
		APIKey:        "sk-test-key",
		TimeoutSec:    5,
		MaxTokens:     100,
	}
}

func fallbackMessages() []Message {
	return []Message{{Role: "user", Content: "Goal: undo last commit"}}
}

func TestClientFallsBackOnRetryableProviderFailure(t *testing.T) {
	var mu sync.Mutex
	var models []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req recordedChat
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		models = append(models, req.Model)
		count := len(models)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if count == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"slow down"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"fallback reply"}}]}`))
	}))
	t.Cleanup(srv.Close)

	client := NewClient(fallbackTestProvider(srv.URL, "primary-model", "fallback-model"))
	if client.ModelName() != "primary-model" {
		t.Fatalf("model before call = %q", client.ModelName())
	}
	got, err := client.Complete(context.Background(), fallbackMessages())
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if got != "fallback reply" {
		t.Fatalf("content = %q", got)
	}
	if client.ModelName() != "fallback-model" {
		t.Fatalf("model after fallback = %q, want fallback-model", client.ModelName())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(models) != 2 || models[0] != "primary-model" || models[1] != "fallback-model" {
		t.Fatalf("provider models = %v, want [primary-model fallback-model]", models)
	}
}

func TestClientNoFallbackOnSuccess(t *testing.T) {
	var models []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req recordedChat
		_ = json.NewDecoder(r.Body).Decode(&req)
		models = append(models, req.Model)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"primary reply"}}]}`))
	}))
	t.Cleanup(srv.Close)

	client := NewClient(fallbackTestProvider(srv.URL, "primary-model", "fallback-model"))
	got, err := client.Complete(context.Background(), fallbackMessages())
	if err != nil || got != "primary reply" {
		t.Fatalf("Complete = %q, %v", got, err)
	}
	if len(models) != 1 || models[0] != "primary-model" {
		t.Fatalf("provider models = %v", models)
	}
	if client.ModelName() != "primary-model" {
		t.Fatalf("model = %q", client.ModelName())
	}
}

func TestClientNoFallbackOnCredentialRejection(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key"}}`))
	}))
	t.Cleanup(srv.Close)

	client := NewClient(fallbackTestProvider(srv.URL, "primary-model", "fallback-model"))
	_, err := client.Complete(context.Background(), fallbackMessages())
	if err == nil || !strings.Contains(err.Error(), "provider rejected the credentials") {
		t.Fatalf("error = %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1 (no fallback on 401)", calls)
	}
}

func TestClientNoDuplicateOrEmptyFallback(t *testing.T) {
	cases := []struct {
		name     string
		fallback string
	}{
		{"same as primary", "primary-model"},
		{"empty fallback", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":{"message":"boom"}}`))
			}))
			t.Cleanup(srv.Close)
			client := NewClient(fallbackTestProvider(srv.URL, "primary-model", tc.fallback))
			if _, err := client.Complete(context.Background(), fallbackMessages()); err == nil {
				t.Fatal("expected error")
			}
			if calls != 1 {
				t.Fatalf("calls = %d, want 1", calls)
			}
		})
	}
}

func TestClientFallbackBothFailReturnsFallbackError(t *testing.T) {
	var models []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req recordedChat
		_ = json.NewDecoder(r.Body).Decode(&req)
		models = append(models, req.Model)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"message":"upstream down"}}`))
	}))
	t.Cleanup(srv.Close)

	provider := fallbackTestProvider(srv.URL, "primary-model", "fallback-model")
	client := NewClient(provider)
	_, err := client.Complete(context.Background(), fallbackMessages())
	if err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Fatalf("error = %v", err)
	}
	if len(models) != 2 || models[1] != "fallback-model" {
		t.Fatalf("provider models = %v", models)
	}
	if client.ModelName() != "primary-model" {
		t.Fatalf("model after failure = %q, want configured primary", client.ModelName())
	}
}

func TestClientFallbackTimeoutRetryable(t *testing.T) {
	var models []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req recordedChat
		_ = json.NewDecoder(r.Body).Decode(&req)
		models = append(models, req.Model)
		if req.Model == "primary-model" {
			time.Sleep(1300 * time.Millisecond)
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"fallback after timeout"}}]}`))
	}))
	t.Cleanup(srv.Close)

	provider := fallbackTestProvider(srv.URL, "primary-model", "fallback-model")
	provider.TimeoutSec = 1
	client := NewClient(provider)
	got, err := client.Complete(context.Background(), fallbackMessages())
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if got != "fallback after timeout" {
		t.Fatalf("content = %q", got)
	}
	if len(models) != 2 || models[1] != "fallback-model" {
		t.Fatalf("provider models = %v", models)
	}
}
