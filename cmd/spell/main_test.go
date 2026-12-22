package main

import (
	"reflect"
	"testing"
)

var testTools = map[string]bool{
	"git": true, "kubectl": true, "aws": true, "cf": true, "fly": true,
}

func split(t *testing.T, args []string, strict bool) (flags []string, positionals []string) {
	t.Helper()
	flags, positionals, err := splitFlags(args, testTools, strict)
	if err != nil {
		t.Fatalf("splitFlags(%v): %v", args, err)
	}
	return flags, positionals
}

func TestSplitFlagsInterspersed(t *testing.T) {
	flags, positionals := split(t, []string{"web", "--addr", "127.0.0.1:7788"}, true)
	if !reflect.DeepEqual(positionals, []string{"web"}) {
		t.Fatalf("positionals = %v", positionals)
	}
	if !reflect.DeepEqual(flags, []string{"--addr", "127.0.0.1:7788"}) {
		t.Fatalf("flags = %v", flags)
	}

	flags, positionals = split(t, []string{"deploy", "-n", "3", "--json"}, true)
	if !reflect.DeepEqual(positionals, []string{"deploy"}) {
		t.Fatalf("positionals = %v", positionals)
	}
	if !reflect.DeepEqual(flags, []string{"-n", "3", "--json"}) {
		t.Fatalf("flags = %v", flags)
	}

	flags, positionals = split(t, []string{"search", "--tool=git", "extra"}, true)
	if !reflect.DeepEqual(positionals, []string{"search", "extra"}) {
		t.Fatalf("positionals = %v", positionals)
	}
	if !reflect.DeepEqual(flags, []string{"--tool=git"}) {
		t.Fatalf("flags = %v", flags)
	}
}

func TestSplitFlagsDoubleDashStopsParsing(t *testing.T) {
	flags, positionals := split(t, []string{"query", "--", "-n", "5"}, true)
	if !reflect.DeepEqual(positionals, []string{"query", "-n", "5"}) {
		t.Fatalf("positionals = %v", positionals)
	}
	if len(flags) != 0 {
		t.Fatalf("flags = %v", flags)
	}
}

func TestSplitFlagsBoolFlagsTakeNoValue(t *testing.T) {
	flags, positionals := split(t, []string{"--yes", "goal", "--json"}, true)
	if !reflect.DeepEqual(positionals, []string{"goal"}) {
		t.Fatalf("positionals = %v", positionals)
	}
	if !reflect.DeepEqual(flags, []string{"--yes", "--json"}) {
		t.Fatalf("flags = %v", flags)
	}
}

func TestSplitFlagsToolPassthrough(t *testing.T) {
	// Flags after a known tool belong to the tool, not to spell.
	flags, positionals := split(t, []string{"git", "commit", "--amend"}, true)
	if len(flags) != 0 {
		t.Fatalf("flags = %v", flags)
	}
	if !reflect.DeepEqual(positionals, []string{"git", "commit", "--amend"}) {
		t.Fatalf("positionals = %v", positionals)
	}

	flags, positionals = split(t, []string{"kubectl", "get", "pods", "-o", "wide"}, true)
	if len(flags) != 0 {
		t.Fatalf("flags = %v", flags)
	}
	if !reflect.DeepEqual(positionals, []string{"kubectl", "get", "pods", "-o", "wide"}) {
		t.Fatalf("positionals = %v", positionals)
	}

	// Alias matching is case-insensitive.
	flags, positionals = split(t, []string{"CF", "dns", "records", "list", "-z", "example.com"}, true)
	if len(flags) != 0 {
		t.Fatalf("flags = %v", flags)
	}
	if !reflect.DeepEqual(positionals, []string{"CF", "dns", "records", "list", "-z", "example.com"}) {
		t.Fatalf("positionals = %v", positionals)
	}

	// Flags before the tool still belong to spell.
	flags, positionals = split(t, []string{"--json", "git", "log", "-n", "1"}, true)
	if !reflect.DeepEqual(flags, []string{"--json"}) {
		t.Fatalf("flags = %v", flags)
	}
	if !reflect.DeepEqual(positionals, []string{"git", "log", "-n", "1"}) {
		t.Fatalf("positionals = %v", positionals)
	}
}

func TestSplitFlagsUnknownFlag(t *testing.T) {
	if _, _, err := splitFlags([]string{"--definitely-not-a-flag"}, testTools, true); err == nil {
		t.Fatal("strict mode should reject unknown flags")
	}
	flags, positionals, err := splitFlags([]string{"--definitely-not-a-flag", "query"}, testTools, false)
	if err != nil {
		t.Fatalf("tolerant mode should drop unknown flags: %v", err)
	}
	if len(flags) != 0 || !reflect.DeepEqual(positionals, []string{"query"}) {
		t.Fatalf("tolerant mode result: %v %v", flags, positionals)
	}
}

func TestParseArgsWebWithAddr(t *testing.T) {
	cfg, err := parseArgsStage([]string{"web", "--addr", "0.0.0.0:9999"}, testTools, true)
	if err != nil {
		t.Fatalf("parseArgsStage: %v", err)
	}
	if len(cfg.rest) != 1 || cfg.rest[0] != "web" {
		t.Fatalf("rest = %v", cfg.rest)
	}
	if cfg.addr != "0.0.0.0:9999" {
		t.Fatalf("addr = %q", cfg.addr)
	}
}

func TestParseArgsSearchWithLimitAndJSON(t *testing.T) {
	cfg, err := parseArgsStage([]string{"undo last commit", "-n", "3", "--json", "-t", "git"}, testTools, true)
	if err != nil {
		t.Fatalf("parseArgsStage: %v", err)
	}
	if len(cfg.rest) != 1 || cfg.rest[0] != "undo last commit" {
		t.Fatalf("rest = %v", cfg.rest)
	}
	if cfg.limit != 3 || !cfg.jsonOut || cfg.tool != "git" {
		t.Fatalf("config = %+v", cfg)
	}
}

func TestParseArgsToolCommandPassesFlagsThrough(t *testing.T) {
	cfg, err := parseArgsStage([]string{"git", "commit", "--amend"}, testTools, true)
	if err != nil {
		t.Fatalf("parseArgsStage: %v", err)
	}
	if !reflect.DeepEqual(cfg.rest, []string{"git", "commit", "--amend"}) {
		t.Fatalf("rest = %v", cfg.rest)
	}
}

func TestParseArgsHelpRequested(t *testing.T) {
	cfg, err := parseArgs([]string{"-h"})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if !cfg.helpRequested {
		t.Fatal("expected helpRequested")
	}
	cfg, err = parseArgs([]string{"--help"})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if !cfg.helpRequested {
		t.Fatal("expected helpRequested for --help")
	}
}

func TestParseArgsStrictRejectsUnknownFlag(t *testing.T) {
	if _, err := parseArgsStage([]string{"--definitely-not-a-flag"}, testTools, true); err == nil {
		t.Fatal("expected error for unknown flag")
	}
	// Tolerant stage one accepts unknown flags (they may belong to a tool).
	if _, err := parseArgsStage([]string{"--definitely-not-a-flag"}, testTools, false); err != nil {
		t.Fatalf("stage one should tolerate unknown flags: %v", err)
	}
}

func TestParseArgsRunAndYes(t *testing.T) {
	cfg, err := parseArgsStage([]string{"cast", "rollback", "-r", "--yes", "--allow-destructive"}, testTools, true)
	if err != nil {
		t.Fatalf("parseArgsStage: %v", err)
	}
	if len(cfg.rest) != 2 || cfg.rest[0] != "cast" || cfg.rest[1] != "rollback" {
		t.Fatalf("rest = %v", cfg.rest)
	}
	if !cfg.run || !cfg.yes || !cfg.allowDestructive {
		t.Fatalf("config = %+v", cfg)
	}
}
