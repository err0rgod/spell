package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"spell/internal/spellbook"
)

// operandLookupLibrary builds a small docker pack with a nested command used
// to test trailing operands in direct command lookups.
func operandLookupLibrary(t *testing.T) *spellbook.Library {
	t.Helper()
	ctx := context.Background()
	result := spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID: "docker", Name: "docker", Summary: "Docker CLI", Version: "test",
			SourceKind: "help", AdapterVersion: "1",
		},
		Entries: []spellbook.Entry{{
			ID: "docker:container:attach", Tool: "docker", Path: []string{"container", "attach"},
			Summary:  "Attach local standard input, output, and error streams to a running container",
			Intent:   "attach container running",
			Synopsis: "docker container attach [OPTIONS] CONTAINER",
			Args:     []spellbook.Arg{{Name: "CONTAINER", Required: true}},
			Flags: []spellbook.Flag{
				{Name: "detach-keys", Type: "string", Description: "Override the key sequence for detaching a container"},
				{Name: "no-stdin", Type: "bool", Description: "Do not attach STDIN"},
			},
		}},
	}
	prepared, err := spellbook.PrepareResults([]spellbook.Result{result})
	if err != nil {
		t.Fatalf("PrepareResults: %v", err)
	}
	path := filepath.Join(t.TempDir(), "docker.db")
	if _, err := spellbook.BuildDB(ctx, path, prepared); err != nil {
		t.Fatalf("BuildDB: %v", err)
	}
	store, err := spellbook.Open(ctx, path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return spellbook.NewLibrary(store)
}

func TestLookupTrailingOperandResolvesLongestCommandPath(t *testing.T) {
	lib := operandLookupLibrary(t)
	var buf bytes.Buffer
	err := runLookup(context.Background(), lib, []string{"docker", "container", "attach", "wizardly_meitner"}, &cliConfig{}, &buf)
	if err != nil {
		t.Fatalf("runLookup: %v", err)
	}
	out := buf.String()
	if strings.Contains(out, "No matching commands") {
		t.Fatalf("operand lookup returned no match:\n%s", out)
	}
	for _, want := range []string{"docker container attach", "docker container attach [OPTIONS] CONTAINER", "CONTAINER"} {
		if !strings.Contains(out, want) {
			t.Fatalf("anatomy output missing %q:\n%s", want, out)
		}
	}
}

func TestLookupTrailingOperandJSON(t *testing.T) {
	lib := operandLookupLibrary(t)
	var buf bytes.Buffer
	cfg := &cliConfig{}
	err := runLookup(context.Background(), lib, []string{"docker", "container", "attach", "wizardly_meitner", "--json"}, cfg, &buf)
	if err != nil {
		t.Fatalf("runLookup: %v", err)
	}
	if !cfg.jsonOut {
		t.Fatal("trailing --json should enable JSON output")
	}
	var entry spellbook.Entry
	decodeJSON(t, buf.Bytes(), &entry)
	if entry.ID != "docker:container:attach" {
		t.Fatalf("entry ID = %q, want docker:container:attach", entry.ID)
	}
}

func TestLookupUnknownLeadingPathDoesNotFallBackToRoot(t *testing.T) {
	lib := operandLookupLibrary(t)
	var buf bytes.Buffer
	if err := runLookup(context.Background(), lib, []string{"docker", "wizardly_meitner"}, &cliConfig{}, &buf); err != nil {
		t.Fatalf("runLookup: %v", err)
	}
	if strings.Contains(buf.String(), "docker container attach [OPTIONS] CONTAINER") {
		t.Fatalf("unknown command unexpectedly resolved nested entry:\n%s", buf.String())
	}
}
