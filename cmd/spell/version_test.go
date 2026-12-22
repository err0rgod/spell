package main

import (
	"reflect"
	"testing"
)

func TestHasPositionalBeforeFlag(t *testing.T) {
	cases := []struct {
		args  []string
		names []string
		want  bool
	}{
		{[]string{"-h"}, []string{"h", "help"}, false},
		{[]string{"--help"}, []string{"h", "help"}, false},
		{[]string{"--version"}, []string{"version"}, false},
		{[]string{"git", "commit", "--help"}, []string{"h", "help"}, true},
		{[]string{"git", "commit", "-h"}, []string{"h", "help"}, true},
		{[]string{"--json", "git", "log", "--version"}, []string{"version"}, true},
		{[]string{"-n", "3", "--help"}, []string{"h", "help"}, false},
		{[]string{"undo last commit"}, []string{"h", "help"}, true},
	}
	for _, tc := range cases {
		if got := hasPositionalBeforeFlag(tc.args, tc.names...); got != tc.want {
			t.Errorf("hasPositionalBeforeFlag(%v, %v) = %v, want %v", tc.args, tc.names, got, tc.want)
		}
	}
}

func TestPackSubcommandSkipsFlagValues(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"--source", "X", "list"}, "list"},
		{[]string{"--source", "X", "add", "gh"}, "add"},
		{[]string{"--source=X", "list"}, "list"},
		{[]string{"-n", "3", "list"}, "list"},
		{[]string{"--json", "list"}, "list"},
		{[]string{"list", "--json"}, "list"},
		{[]string{"add", "gh", "--source", "X"}, "add"},
		{[]string{"git", "commit"}, ""},
		{[]string{"--json", "git", "log"}, ""},
		{[]string{"cast", "deploy"}, ""},
		{[]string{"undo", "last", "commit"}, ""},
		{[]string{"--"}, ""},
	}
	for _, tc := range cases {
		if got := packSubcommand(tc.args); got != tc.want {
			t.Errorf("packSubcommand(%v) = %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestSplitFlagsToolPassthroughUnchanged(t *testing.T) {
	tools := map[string]bool{"git": true, "gh": true}
	flags, positionals, err := splitFlags([]string{"git", "commit", "--help"}, tools, true)
	if err != nil {
		t.Fatalf("splitFlags: %v", err)
	}
	if len(flags) != 0 || !reflect.DeepEqual(positionals, []string{"git", "commit", "--help"}) {
		t.Fatalf("git commit --help should pass through: flags=%v positionals=%v", flags, positionals)
	}
}
