package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runQuietCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	handled, err := maybeRunQuietCommand(args, &buf)
	if !handled {
		t.Fatalf("quiet command not handled for %v", args)
	}
	return buf.String(), err
}

func TestQuietCommandStatusAndToggle(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("SPELL_CONFIG", cfgPath)
	t.Setenv("SPELL_QUIET", "")
	os.Unsetenv("SPELL_QUIET")

	out, err := runQuietCmd(t, "quiet", "--check")
	if err != nil || strings.TrimSpace(out) != "off" {
		t.Fatalf("default check = %q, %v", out, err)
	}
	out, err = runQuietCmd(t, "quiet", "on")
	if err != nil || !strings.Contains(out, "on") {
		t.Fatalf("quiet on = %q, %v", out, err)
	}
	out, err = runQuietCmd(t, "quiet", "--check")
	if err != nil || strings.TrimSpace(out) != "on" {
		t.Fatalf("check after on = %q, %v", out, err)
	}
	out, err = runQuietCmd(t, "quiet")
	if err != nil || !strings.Contains(out, "quiet mode is on") {
		t.Fatalf("status = %q, %v", out, err)
	}
	out, err = runQuietCmd(t, "quiet", "off")
	if err != nil || !strings.Contains(out, "off") {
		t.Fatalf("quiet off = %q, %v", out, err)
	}
}

func TestQuietCommandRejectsInvalidArguments(t *testing.T) {
	t.Setenv("SPELL_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	for _, args := range [][]string{
		{"quiet", "bogus"},
		{"quiet", "on", "off"},
		{"quiet", "--check", "on"},
	} {
		var buf bytes.Buffer
		handled, err := maybeRunQuietCommand(args, &buf)
		if !handled || err == nil {
			t.Fatalf("%v: handled=%v err=%v", args, handled, err)
		}
		if code := exitCodeOf(t, err); code != 2 {
			t.Fatalf("%v: exit code = %d, want 2", args, code)
		}
	}
	var buf bytes.Buffer
	if handled, err := maybeRunQuietCommand([]string{"git", "status"}, &buf); handled || err != nil {
		t.Fatalf("non-quiet command handled: handled=%v err=%v", handled, err)
	}
}
