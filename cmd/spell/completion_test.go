package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// exitCodeOf returns the exit status carried by an *exitCoder error.
func exitCodeOf(t *testing.T, err error) int {
	t.Helper()
	var ec *exitCoder
	if !errors.As(err, &ec) {
		t.Fatalf("expected *exitCoder, got %T: %v", err, err)
	}
	return ec.code
}

// assertASCIIOnly fails the test when s contains non-ASCII characters or an em
// dash. Newlines and tabs are allowed.
func assertASCIIOnly(t *testing.T, label, s string) {
	t.Helper()
	if strings.ContainsRune(s, '\u2014') {
		t.Fatalf("%s contains an em dash", label)
	}
	if !utf8.ValidString(s) {
		t.Fatalf("%s is not valid UTF-8", label)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\n' || c == '\r' || c == '\t' {
			continue
		}
		if c < 0x20 || c > 0x7e {
			t.Fatalf("%s contains non-ASCII byte 0x%02x at offset %d", label, c, i)
		}
	}
}

func TestCompletionScripts(t *testing.T) {
	cases := []struct {
		shell string
		want  []string
	}{
		{
			shell: "bash",
			want: []string{
				"_spell_complete()",
				"complete -F _spell_complete spell",
				"command spell complete --line",
				"--plain",
				"menu-complete",
				"menu-complete-backward",
				"show-all-if-ambiguous",
			},
		},
		{
			shell: "zsh",
			want: []string{
				"#compdef spell",
				"_spell()",
				"compdef _spell spell",
				"compadd",
				"zmodload -i zsh/complist",
				"zstyle ':completion:*' menu yes select",
				"zstyle ':completion:*:unambiguous' format ''",
				"compadd -Q -l -d displays --",
				"compinit -u",
				"quiet --check",
				"_spell_quiet_wrap_autocomplete",
				".autocomplete:async:complete:_spell_orig",
				"$'\\e[96m'",
				"NO_COLOR",
				"command spell complete --line",
				"--plain",
			},
		},
		{
			shell: "fish",
			want: []string{
				"function __spell_complete",
				"complete -c spell",
				"commandline -cp",
				"command spell complete --line",
				"--plain",
			},
		},
		{
			shell: "powershell",
			want: []string{
				"Register-ArgumentCompleter -Native -CommandName spell",
				"CompletionResult",
				"Test-SpellCompletionLine",
				"spell complete",
				"--line=",
				"--plain",
				"[version]'7.2'",
				"SPELL_NO_PREDICTION",
				"SPELL_PREDICTOR_DIR",
				"SPELL_PSREADLINE_VIEW",
				"SpellPredictor.psd1",
				"Import-Module -Name $spellPredictorPath",
				"PredictionSource",
				"PredictionViewStyle",
				"HistoryAndPlugin",
				"quiet --check",
				"Set-PSReadLineKeyHandler -Key Tab",
				"GetBufferState",
				"NextSuggestion",
				"AcceptSuggestion",
				"TabCompleteNext",
			},
		},
	}
	outputs := map[string]string{}
	for _, tc := range cases {
		t.Run(tc.shell, func(t *testing.T) {
			var buf bytes.Buffer
			handled, err := maybeRunCompletionCommand([]string{"completion", tc.shell}, &buf)
			if err != nil {
				t.Fatalf("completion %s: %v", tc.shell, err)
			}
			if !handled {
				t.Fatalf("completion %s was not handled", tc.shell)
			}
			script := buf.String()
			if strings.TrimSpace(script) == "" {
				t.Fatalf("completion %s printed an empty script", tc.shell)
			}
			assertASCIIOnly(t, "script "+tc.shell, script)
			for _, want := range tc.want {
				if !strings.Contains(script, want) {
					t.Fatalf("script %s missing %q:\n%s", tc.shell, want, script)
				}
			}
			outputs[tc.shell] = script
		})
	}
	// pwsh is an alias for powershell and prints the same script.
	for _, alias := range []string{"pwsh", "PowerShell"} {
		var buf bytes.Buffer
		handled, err := maybeRunCompletionCommand([]string{"completion", alias}, &buf)
		if err != nil || !handled {
			t.Fatalf("completion %s: handled=%v err=%v", alias, handled, err)
		}
		if buf.String() != outputs["powershell"] {
			t.Fatalf("completion %s did not print the powershell script", alias)
		}
	}
}

func TestCompletionPowerShellAdaptivePredictor(t *testing.T) {
	var buf bytes.Buffer
	handled, err := maybeRunCompletionCommand([]string{"completion", "powershell"}, &buf)
	if err != nil || !handled {
		t.Fatalf("completion powershell: handled=%v err=%v", handled, err)
	}
	script := buf.String()
	assertASCIIOnly(t, "script powershell", script)

	completerIdx := strings.Index(script, "Register-ArgumentCompleter -Native -CommandName spell")
	guardIdx := strings.Index(script, "if ($PSVersionTable.PSVersion -ge [version]'7.2') {")
	if completerIdx < 0 {
		t.Fatal("powershell script missing the native argument completer")
	}
	if guardIdx < 0 {
		t.Fatal("powershell script missing the PowerShell 7.2 version guard")
	}
	if completerIdx > guardIdx {
		t.Fatal("native argument completer must be registered before the predictor block")
	}
	// Every predictor step must live inside the version-guarded block so
	// Windows PowerShell 5.1 and older PSReadLine never run it.
	for _, marker := range []string{
		"$env:SPELL_NO_PREDICTION",
		"SpellPredictor.psd1",
		"Import-Module -Name $spellPredictorPath",
		"Set-PSReadLineOption",
		"PredictionSource",
		"PredictionViewStyle",
		"HistoryAndPlugin",
		"quiet --check",
		"Set-PSReadLineKeyHandler",
		"GetBufferState",
		"NextSuggestion",
		"AcceptSuggestion",
		"TabCompleteNext",
	} {
		idx := strings.Index(script, marker)
		if idx < 0 {
			t.Fatalf("powershell script missing %q", marker)
		}
		if idx < guardIdx {
			t.Fatalf("powershell predictor marker %q appears before the 7.2 guard", marker)
		}
	}

	// Module lookup order: env override, script root, spell binary directory,
	// then the Unix install location.
	last := -1
	for _, marker := range []string{
		"$env:SPELL_PREDICTOR_DIR",
		"$PSScriptRoot",
		"Get-Command -Name spell",
		"'.local'",
	} {
		idx := strings.Index(script, marker)
		if idx < 0 {
			t.Fatalf("powershell script missing module lookup marker %q", marker)
		}
		if idx < guardIdx {
			t.Fatalf("powershell module lookup marker %q appears before the 7.2 guard", marker)
		}
		if idx < last {
			t.Fatalf("powershell module lookup marker %q is out of order", marker)
		}
		last = idx
	}

	// Avoid PowerShell 7-only parse-time constructs so Windows PowerShell 5.1
	// can load the whole script.
	for _, forbidden := range []string{"??", "&&", "||", " ? "} {
		if strings.Contains(script, forbidden) {
			t.Fatalf("powershell script contains 7-only syntax %q", forbidden)
		}
	}
}

func TestCompletionUsageHelp(t *testing.T) {
	for _, flag := range []string{"--help", "-h"} {
		var buf bytes.Buffer
		handled, err := maybeRunCompletionCommand([]string{"completion", flag}, &buf)
		if err != nil {
			t.Fatalf("completion %s: %v", flag, err)
		}
		if !handled {
			t.Fatalf("completion %s was not handled", flag)
		}
		out := buf.String()
		if out != completionUsage {
			t.Fatalf("completion %s printed unexpected usage: %q", flag, out)
		}
		for _, want := range []string{"spell completion <shell>", "bash", "zsh", "fish", "powershell", "pwsh"} {
			if !strings.Contains(out, want) {
				t.Fatalf("completion usage missing %q:\n%s", want, out)
			}
		}
		assertASCIIOnly(t, "completion usage", out)
	}
}

func TestCompletionUsageErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing shell", []string{"completion"}, "requires a shell"},
		{"unknown shell", []string{"completion", "tcsh"}, "unknown shell"},
		{"extra argument", []string{"completion", "bash", "extra"}, "extra arguments"},
		{"unknown flag", []string{"completion", "--nope", "bash"}, "invalid flag"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			handled, err := maybeRunCompletionCommand(tc.args, &buf)
			if !handled {
				t.Fatal("expected completion command to be handled")
			}
			if err == nil {
				t.Fatal("expected an error")
			}
			if code := exitCodeOf(t, err); code != 2 {
				t.Fatalf("exit code = %d, want 2", code)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.want)
			}
			if buf.Len() != 0 {
				t.Fatalf("error case wrote to output: %q", buf.String())
			}
		})
	}
}

func TestCompletionNotHandledForOtherCommands(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"git", "status"},
		{"--json", "git", "status"},
		{"completionx"},
	} {
		var buf bytes.Buffer
		handled, err := maybeRunCompletionCommand(args, &buf)
		if handled || err != nil {
			t.Fatalf("args %v: handled=%v err=%v", args, handled, err)
		}
	}
}

func TestCompletionWorksBeforeSpellbookOpen(t *testing.T) {
	// Completion scripts must not require opening packs. Point the spellbook
	// at an invalid path; run still succeeds because completion is handled
	// before spellbook.OpenDefault.
	t.Setenv("SPELL_SPELLBOOK", "Z:\\does-not-exist\\spellbook.sqlite")
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	runErr := run([]string{"completion", "bash"})
	_ = w.Close()
	os.Stdout = old
	data, readErr := io.ReadAll(r)
	_ = r.Close()
	if readErr != nil {
		t.Fatalf("read stdout: %v", readErr)
	}
	if runErr != nil {
		t.Fatalf("run completion bash: %v", runErr)
	}
	if !strings.Contains(string(data), "_spell_complete") {
		t.Fatalf("run completion bash printed unexpected output: %q", string(data))
	}
	// Missing shell exits with status 2 through the normal CLI error path.
	runErr = run([]string{"completion"})
	if runErr == nil {
		t.Fatal("expected error for missing shell")
	}
	if code := exitCodeOf(t, runErr); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
}

func TestPlainCandidateSafe(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"commit", true},
		{"--amend", true},
		{"-a", true},
		{"", false},
		{"git commit", false},
		{"a\tb", false},
		{"a\nb", false},
		{"a\rb", false},
		{"a\x00b", false},
		{"a\u00a0b", false},
		{string([]byte{0xff, 'a'}), false},
	}
	for _, tc := range cases {
		if got := plainCandidateSafe(tc.text); got != tc.want {
			t.Fatalf("plainCandidateSafe(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestRunCompletePlain(t *testing.T) {
	lib := testLibrary(t)
	cases := []struct {
		name   string
		line   string
		cursor int
		want   []string
		absent []string
	}{
		{
			name:   "git command prefix",
			line:   "git com",
			cursor: 7,
			want:   []string{"commit"},
			absent: []string{"git commit", "Record changes"},
		},
		{
			name:   "git empty prefix",
			line:   "git ",
			cursor: 4,
			want:   []string{"commit", "reset", "revert", "push", "status", "log", "clean"},
		},
		{
			name:   "git flags",
			line:   "git commit --",
			cursor: 14,
			want:   []string{"--amend", "--message", "--all", "--no-verify"},
		},
		{
			name:   "empty line tools",
			line:   "",
			cursor: 0,
			want:   []string{"git", "curl", "gh"},
			absent: []string{"Distributed version control", "GitHub CLI"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			cfg := &cliConfig{plainOut: true, line: tc.line, lineProvided: true, cursor: tc.cursor}
			if err := runComplete(context.Background(), lib, cfg, &buf); err != nil {
				t.Fatalf("runComplete: %v", err)
			}
			out := buf.String()
			if out == "" {
				t.Fatalf("expected candidates for %q", tc.line)
			}
			if !strings.HasSuffix(out, "\n") {
				t.Fatalf("output should end with newline: %q", out)
			}
			lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
			seen := make(map[string]bool, len(lines))
			for _, line := range lines {
				if line == "" {
					t.Fatalf("plain output contains a blank line: %q", out)
				}
				if !plainCandidateSafe(line) {
					t.Fatalf("plain candidate %q is not a single safe token", line)
				}
				for _, r := range line {
					if unicode.IsSpace(r) || unicode.IsControl(r) {
						t.Fatalf("plain candidate %q contains whitespace or control chars", line)
					}
				}
				seen[line] = true
			}
			for _, want := range tc.want {
				if !seen[want] {
					t.Fatalf("plain output missing %q:\n%s", want, out)
				}
			}
			for _, bad := range tc.absent {
				if strings.Contains(out, bad) {
					t.Fatalf("plain output should not contain %q:\n%s", bad, out)
				}
			}
		})
	}
}

func TestRunCompletePlainEmptyResult(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	cfg := &cliConfig{plainOut: true, line: "git zzzqqq", lineProvided: true, cursor: 10}
	if err := runComplete(context.Background(), lib, cfg, &buf); err != nil {
		t.Fatalf("runComplete: %v", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("empty result should print nothing, got %q", buf.String())
	}
}

func TestRunCompletePlainRejectsJSON(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	cfg := &cliConfig{plainOut: true, jsonOut: true, line: "git com", lineProvided: true, cursor: 7}
	err := runComplete(context.Background(), lib, cfg, &buf)
	if err == nil {
		t.Fatal("expected error for --plain with --json")
	}
	if code := exitCodeOf(t, err); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(err.Error(), "--plain") || !strings.Contains(err.Error(), "--json") {
		t.Fatalf("unexpected error: %v", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("rejected command wrote output: %q", buf.String())
	}
}

func TestRunCompletePlainMissingLine(t *testing.T) {
	lib := testLibrary(t)
	var buf bytes.Buffer
	err := runComplete(context.Background(), lib, &cliConfig{plainOut: true}, &buf)
	if err == nil {
		t.Fatal("expected error without --line")
	}
	if code := exitCodeOf(t, err); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if buf.Len() != 0 {
		t.Fatalf("missing line wrote output: %q", buf.String())
	}
}

func TestParseArgsPlainAndCompletion(t *testing.T) {
	cfg, err := parseArgsStage([]string{"complete", "--line", "git com", "--cursor", "7", "--plain"}, testTools, true)
	if err != nil {
		t.Fatalf("parseArgsStage: %v", err)
	}
	if !cfg.lineProvided || cfg.line != "git com" || cfg.cursor != 7 || !cfg.plainOut || cfg.jsonOut {
		t.Fatalf("cfg = %+v", cfg)
	}
	if len(cfg.rest) != 1 || cfg.rest[0] != "complete" {
		t.Fatalf("rest = %v", cfg.rest)
	}

	cfg, err = parseArgsStage([]string{"completion", "bash"}, testTools, true)
	if err != nil {
		t.Fatalf("parseArgsStage: %v", err)
	}
	if len(cfg.rest) != 2 || cfg.rest[0] != "completion" || cfg.rest[1] != "bash" {
		t.Fatalf("rest = %v", cfg.rest)
	}

	// A tool-like token after completion is an argument to completion, not a
	// tool invocation, so spell flags stay spell flags.
	cfg, err = parseArgsStage([]string{"completion", "--help"}, testTools, true)
	if err != nil {
		t.Fatalf("parseArgsStage: %v", err)
	}
	if !cfg.helpRequested {
		t.Fatalf("help not requested: %+v", cfg)
	}

	// "completion" is reserved so a known tool-like shell argument does not
	// switch to tool passthrough.
	cfg, err = parseArgsStage([]string{"completion", "git", "--json"}, testTools, true)
	if err != nil {
		t.Fatalf("parseArgsStage: %v", err)
	}
	if !cfg.jsonOut {
		t.Fatalf("json flag after completion should be a spell flag: %+v", cfg)
	}
	if len(cfg.rest) != 2 || cfg.rest[1] != "git" {
		t.Fatalf("rest = %v", cfg.rest)
	}
}

func TestUsageListsCompletionAndPlain(t *testing.T) {
	assertASCIIOnly(t, "usageLines", usageLines)
	for _, want := range []string{
		"spell completion <shell>",
		"spell complete --line L --cursor N --plain",
		"--plain",
		"bash, zsh, fish",
	} {
		if !strings.Contains(usageLines, want) {
			t.Fatalf("usageLines missing %q", want)
		}
	}
	assertASCIIOnly(t, "completionUsage", completionUsage)
}
