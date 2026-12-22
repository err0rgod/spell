package tui

import "testing"

func TestTruncate(t *testing.T) {
	if got := truncate("git commit", 8); got != "git c..." {
		t.Fatalf("truncate = %q", got)
	}
	if got := truncate("short", 20); got != "short" {
		t.Fatalf("truncate = %q", got)
	}
	if got := truncate("abc", 2); got != "ab" {
		t.Fatalf("truncate small max = %q", got)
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
