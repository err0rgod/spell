package tui

import (
	"strings"
	"testing"
)

func TestScanTokensUnaffectedByTruncate(t *testing.T) {
	// truncate is a display helper; ensure it handles plain and long strings.
	if got := truncate("git commit", 8); got != "git c..." {
		t.Fatalf("truncate = %q", got)
	}
	if got := truncate("short", 20); got != "short" {
		t.Fatalf("truncate = %q", got)
	}
}

func TestPrevNextRune(t *testing.T) {
	s := "aébc"
	if got := prevRune(s, 3); got != 1 {
		t.Fatalf("prevRune = %d", got)
	}
	if got := nextRune(s, 1); got != 3 {
		t.Fatalf("nextRune = %d", got)
	}
	if prevRune(s, 0) != 0 || nextRune(s, len(s)) != len(s) {
		t.Fatal("bounds not respected")
	}
}

func TestModelAcceptAndInsert(t *testing.T) {
	m := newModel(nil, "git ")
	m.suggest = []suggestStub{{text: "commit", start: 4, end: 4}}.toSuggestions()
	m.sel = 0
	m.accept()
	if m.input != "git commit " {
		t.Fatalf("input = %q", m.input)
	}
	m.insert("x")
	if !strings.HasSuffix(m.input, "x") || m.cursor != len(m.input) {
		t.Fatalf("insert failed: %q %d", m.input, m.cursor)
	}
}

// suggestStub mirrors the fields used by accept for a focused unit test.
type suggestStub struct {
	text  string
	start int
	end   int
}

func (s suggestStubs) toSuggestions() []completeSuggestion { return nil }
