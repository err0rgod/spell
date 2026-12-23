package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestRunCompleteServeBasic(t *testing.T) {
	lib := testLibrary(t)
	defer lib.Close()
	input := strings.Join([]string{
		`{"id":1,"line":"git comm","cursor":8}`,
		`{"id":"two","line":"git commit --a"}`,
		`{"line":""}`,
		``,
		`not json`,
		`{"id":3,"line":"zzzz"}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := runCompleteServe(context.Background(), lib, strings.NewReader(input), &out); err != nil {
		t.Fatalf("runCompleteServe: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("responses = %d (%q), want 5", len(lines), out.String())
	}
	var first completeServeResponse
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("decode first: %v", err)
	}
	found := false
	for _, s := range first.Suggestions {
		if s.Text == "commit" {
			found = true
		}
	}
	if !found || len(first.Suggestions) == 0 {
		t.Fatalf("first suggestions = %+v", first.Suggestions)
	}
	if first.Error != "" {
		t.Fatalf("first error = %q", first.Error)
	}
	var third completeServeResponse
	if err := json.Unmarshal([]byte(lines[2]), &third); err != nil {
		t.Fatalf("decode third: %v", err)
	}
	if len(third.Suggestions) == 0 {
		t.Fatalf("empty line should suggest tools, got %+v", third)
	}
	var bad completeServeResponse
	if err := json.Unmarshal([]byte(lines[3]), &bad); err != nil {
		t.Fatalf("decode bad: %v", err)
	}
	if bad.Error == "" || bad.Suggestions == nil || len(bad.Suggestions) != 0 {
		t.Fatalf("bad request response = %+v", bad)
	}
	var none completeServeResponse
	if err := json.Unmarshal([]byte(lines[4]), &none); err != nil {
		t.Fatalf("decode none: %v", err)
	}
	if len(none.Suggestions) != 0 || none.Error != "" {
		t.Fatalf("no-match response = %+v", none)
	}
}

func TestReadServeLineLimits(t *testing.T) {
	long := strings.Repeat("x", maxServeLineBytes+10)
	in := long + "\n" + `{"line":"git c"}` + "\n"
	var out bytes.Buffer
	lib := testLibrary(t)
	defer lib.Close()
	if err := runCompleteServe(context.Background(), lib, strings.NewReader(in), &out); err != nil {
		t.Fatalf("runCompleteServe: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("responses = %d (%q)", len(lines), out.String())
	}
	if !strings.Contains(lines[0], "too long") {
		t.Fatalf("first response = %q", lines[0])
	}
	if !strings.Contains(lines[1], "git clean") && !strings.Contains(lines[1], "git commit") {
		t.Fatalf("second response = %q", lines[1])
	}
}
