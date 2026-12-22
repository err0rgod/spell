package main

import (
	"reflect"
	"testing"
)

func TestSplitFlagsInterspersed(t *testing.T) {
	flags, positionals := splitFlags([]string{"web", "--addr", "127.0.0.1:7788"})
	if !reflect.DeepEqual(positionals, []string{"web"}) {
		t.Fatalf("positionals = %v", positionals)
	}
	if !reflect.DeepEqual(flags, []string{"--addr", "127.0.0.1:7788"}) {
		t.Fatalf("flags = %v", flags)
	}

	flags, positionals = splitFlags([]string{"deploy", "-n", "3", "--json"})
	if !reflect.DeepEqual(positionals, []string{"deploy"}) {
		t.Fatalf("positionals = %v", positionals)
	}
	if !reflect.DeepEqual(flags, []string{"-n", "3", "--json"}) {
		t.Fatalf("flags = %v", flags)
	}

	flags, positionals = splitFlags([]string{"search", "--tool=git", "extra"})
	if !reflect.DeepEqual(positionals, []string{"search", "extra"}) {
		t.Fatalf("positionals = %v", positionals)
	}
	if !reflect.DeepEqual(flags, []string{"--tool=git"}) {
		t.Fatalf("flags = %v", flags)
	}
}

func TestSplitFlagsDoubleDashStopsParsing(t *testing.T) {
	flags, positionals := splitFlags([]string{"query", "--", "-n", "5"})
	if !reflect.DeepEqual(positionals, []string{"query", "-n", "5"}) {
		t.Fatalf("positionals = %v", positionals)
	}
	if len(flags) != 0 {
		t.Fatalf("flags = %v", flags)
	}
}

func TestSplitFlagsBoolFlagsTakeNoValue(t *testing.T) {
	flags, positionals := splitFlags([]string{"--yes", "goal", "--json"})
	if !reflect.DeepEqual(positionals, []string{"goal"}) {
		t.Fatalf("positionals = %v", positionals)
	}
	if !reflect.DeepEqual(flags, []string{"--yes", "--json"}) {
		t.Fatalf("flags = %v", flags)
	}
}

func TestParseArgsWebWithAddr(t *testing.T) {
	cfg, err := parseArgs([]string{"web", "--addr", "0.0.0.0:9999"})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if len(cfg.rest) != 1 || cfg.rest[0] != "web" {
		t.Fatalf("rest = %v", cfg.rest)
	}
	if cfg.addr != "0.0.0.0:9999" {
		t.Fatalf("addr = %q", cfg.addr)
	}
}

func TestParseArgsSearchWithLimitAndJSON(t *testing.T) {
	cfg, err := parseArgs([]string{"undo last commit", "-n", "3", "--json", "-t", "git"})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if len(cfg.rest) != 1 || cfg.rest[0] != "undo last commit" {
		t.Fatalf("rest = %v", cfg.rest)
	}
	if cfg.limit != 3 || !cfg.jsonOut || cfg.tool != "git" {
		t.Fatalf("config = %+v", cfg)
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
}

func TestParseArgsInvalidFlag(t *testing.T) {
	if _, err := parseArgs([]string{"--definitely-not-a-flag"}); err == nil {
		t.Fatal("expected error for unknown flag")
	}
}

func TestParseArgsRunAndYes(t *testing.T) {
	cfg, err := parseArgs([]string{"cast", "rollback", "-r", "--yes", "--allow-destructive"})
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if len(cfg.rest) != 2 || cfg.rest[0] != "cast" || cfg.rest[1] != "rollback" {
		t.Fatalf("rest = %v", cfg.rest)
	}
	if !cfg.run || !cfg.yes || !cfg.allowDestructive {
		t.Fatalf("config = %+v", cfg)
	}
}
