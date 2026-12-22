package web_test

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"spell/internal/testbook"
	"spell/internal/web"
)

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	store := testbook.BuildStore(t)
	server, err := web.New(web.Options{Store: store})
	if err != nil {
		t.Fatalf("web.New: %v", err)
	}
	ts := httptest.NewServer(server.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func TestHomePage(t *testing.T) {
	ts := newTestServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	ts.Config.Handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"What do you want to do?", "git", "cloudflare", "data-suggest"} {
		if !strings.Contains(body, want) {
			t.Fatalf("home page missing %q", want)
		}
	}
	if strings.Contains(body, "<script") == false {
		t.Fatalf("home page should include client script")
	}
}

func TestSearchAPI(t *testing.T) {
	ts := newTestServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/search?q=undo%20last%20commit&limit=5", nil)
	ts.Config.Handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	var payload struct {
		Query string `json:"query"`
		Hits  []struct {
			EntryID string `json:"entry_id"`
			Command string `json:"command"`
			URL     string `json:"url"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload.Query != "undo last commit" {
		t.Fatalf("query echo = %q", payload.Query)
	}
	if len(payload.Hits) == 0 {
		t.Fatal("expected hits")
	}
	if !strings.HasPrefix(payload.Hits[0].URL, "/command/") {
		t.Fatalf("hit url = %q", payload.Hits[0].URL)
	}
}

func TestCompleteAPI(t *testing.T) {
	ts := newTestServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/complete?line=git%20com&cursor=7", nil)
	ts.Config.Handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	var payload struct {
		Suggestions []struct {
			Text string `json:"text"`
			Kind string `json:"kind"`
		} `json:"suggestions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	found := false
	for _, s := range payload.Suggestions {
		if s.Text == "commit" && s.Kind == "command" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected commit suggestion, got %+v", payload.Suggestions)
	}
}

func TestToolPageAndCommandPage(t *testing.T) {
	ts := newTestServer(t)
	h := ts.Config.Handler

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/tools/git", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Record changes to the repository") {
		t.Fatalf("tool page: %d", rec.Code)
	}

	// Filtered tool page with pagination params must not error.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/tools/git?q=commit&page=2", nil))
	if rec.Code != 200 {
		t.Fatalf("filtered tool page: %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/command/git:commit", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "git commit --amend") {
		t.Fatalf("command page: %d body: %.200s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/command/nope", nil))
	if rec.Code != 404 {
		t.Fatalf("unknown command should 404, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/tools/unknowntool", nil))
	if rec.Code != 404 {
		t.Fatalf("unknown tool should 404, got %d", rec.Code)
	}
}

func TestAPITools(t *testing.T) {
	ts := newTestServer(t)
	rec := httptest.NewRecorder()
	ts.Config.Handler.ServeHTTP(rec, httptest.NewRequest("GET", "/api/tools", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	var payload struct {
		Tools []struct {
			ID string `json:"id"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(payload.Tools) == 0 {
		t.Fatal("expected tools")
	}
}

func TestStaticAssets(t *testing.T) {
	ts := newTestServer(t)
	for _, path := range []string{"/static/style.css", "/static/app.js"} {
		rec := httptest.NewRecorder()
		ts.Config.Handler.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || rec.Body.Len() == 0 {
			t.Fatalf("%s: status %d len %d", path, rec.Code, rec.Body.Len())
		}
	}
}
