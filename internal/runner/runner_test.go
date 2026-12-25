package runner_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"spell/internal/runner"
)

type fakeExec struct {
	calls [][]string
	code  int
	err   error
}

func (f *fakeExec) run(_ context.Context, argv []string, _ io.Reader, stdout, stderr io.Writer) (int, error) {
	f.calls = append(f.calls, append([]string(nil), argv...))
	if f.code != 0 {
		return f.code, f.err
	}
	_, _ = io.WriteString(stdout, "ran "+argv[0]+"\n")
	return 0, f.err
}

func TestYesRunsNonDestructiveWithoutPrompt(t *testing.T) {
	exec := &fakeExec{}
	var out bytes.Buffer
	r := runner.New(runner.Options{Yes: true, In: strings.NewReader(""), Out: &out, Err: &out, Exec: exec.run})
	cmds := []runner.Command{
		{Argv: []string{"git", "status"}, Explanation: "Show status"},
		{Argv: []string{"git", "log", "-n", "5"}, Explanation: "Show recent commits"},
	}
	if err := r.Run(context.Background(), cmds); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(exec.calls) != 2 {
		t.Fatalf("expected 2 calls, got %d", len(exec.calls))
	}
	if strings.Join(exec.calls[0], " ") != "git status" {
		t.Fatalf("unexpected argv: %v", exec.calls[0])
	}
	display := out.String()
	for _, want := range []string{"$ git status", "Show status", "[1/2]", "[2/2]", "$ git log -n 5"} {
		if !strings.Contains(display, want) {
			t.Fatalf("display missing %q:\n%s", want, display)
		}
	}
}

func TestInteractiveConfirmation(t *testing.T) {
	exec := &fakeExec{}
	var out bytes.Buffer
	r := runner.New(runner.Options{In: strings.NewReader("y\nn\n"), Out: &out, Err: &out, Exec: exec.run})
	cmds := []runner.Command{
		{Argv: []string{"git", "status"}, Explanation: "Show status"},
		{Argv: []string{"git", "log"}, Explanation: "Show log"},
	}
	err := r.Run(context.Background(), cmds)
	if !errors.Is(err, runner.ErrDeclined) {
		t.Fatalf("expected ErrDeclined, got %v", err)
	}
	if len(exec.calls) != 1 {
		t.Fatalf("expected only the confirmed command to run, got %d calls", len(exec.calls))
	}
	if !strings.Contains(out.String(), "Run this command? [y/N]") {
		t.Fatalf("expected confirmation prompt, got:\n%s", out.String())
	}
}

func TestDefaultAnswerDeclines(t *testing.T) {
	exec := &fakeExec{}
	var out bytes.Buffer
	r := runner.New(runner.Options{In: strings.NewReader("\n"), Out: &out, Err: &out, Exec: exec.run})
	err := r.Run(context.Background(), []runner.Command{{Argv: []string{"git", "status"}}})
	if !errors.Is(err, runner.ErrDeclined) {
		t.Fatalf("expected ErrDeclined for empty answer, got %v", err)
	}
	if len(exec.calls) != 0 {
		t.Fatalf("command should not run")
	}
}

func TestDestructiveRequiresTypedYes(t *testing.T) {
	for _, answer := range []string{"y\n", "yes please\n", "YES\n", "\n"} {
		exec := &fakeExec{}
		var out bytes.Buffer
		r := runner.New(runner.Options{In: strings.NewReader(answer), Out: &out, Err: &out, Exec: exec.run})
		err := r.Run(context.Background(), []runner.Command{{Argv: []string{"git", "reset", "--hard", "HEAD~1"}, Explanation: "Discard the last commit"}})
		if !errors.Is(err, runner.ErrDeclined) {
			t.Fatalf("answer %q: expected ErrDeclined, got %v", answer, err)
		}
		if len(exec.calls) != 0 {
			t.Fatalf("answer %q: destructive command must not run", answer)
		}
		if !strings.Contains(out.String(), "WARNING: this command is marked as destructive") {
			t.Fatalf("answer %q: expected destructive warning, got:\n%s", answer, out.String())
		}
	}

	exec := &fakeExec{}
	var out bytes.Buffer
	r := runner.New(runner.Options{In: strings.NewReader("yes\n"), Out: &out, Err: &out, Exec: exec.run})
	err := r.Run(context.Background(), []runner.Command{{Argv: []string{"git", "reset", "--hard", "HEAD~1"}}})
	if err != nil {
		t.Fatalf("expected typed yes to confirm: %v", err)
	}
	if len(exec.calls) != 1 {
		t.Fatalf("expected command to run")
	}
}

func TestYesBlocksDestructive(t *testing.T) {
	exec := &fakeExec{}
	var out bytes.Buffer
	r := runner.New(runner.Options{Yes: true, Out: &out, Err: &out, Exec: exec.run})
	err := r.Run(context.Background(), []runner.Command{{Argv: []string{"kubectl", "delete", "pod", "web-1"}}})
	if !errors.Is(err, runner.ErrBlocked) {
		t.Fatalf("expected ErrBlocked, got %v", err)
	}
	if len(exec.calls) != 0 {
		t.Fatalf("destructive command must not run with --yes alone")
	}
	if !strings.Contains(err.Error(), "--allow-destructive") {
		t.Fatalf("error should explain how to allow: %v", err)
	}
}

func TestYesWithAllowDestructive(t *testing.T) {
	exec := &fakeExec{}
	var out bytes.Buffer
	r := runner.New(runner.Options{Yes: true, AllowDestructive: true, Out: &out, Err: &out, Exec: exec.run})
	err := r.Run(context.Background(), []runner.Command{{Argv: []string{"kubectl", "delete", "pod", "web-1"}, Explanation: "Delete the pod"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(exec.calls) != 1 {
		t.Fatalf("expected command to run")
	}
}

func TestRiskHintsMarkDestructive(t *testing.T) {
	exec := &fakeExec{}
	var out bytes.Buffer
	r := runner.New(runner.Options{Yes: true, Out: &out, Err: &out, Exec: exec.run})
	err := r.Run(context.Background(), []runner.Command{{Argv: []string{"render", "services", "suspend", "srv-1"}, RiskHints: []string{"destructive"}}})
	if !errors.Is(err, runner.ErrBlocked) {
		t.Fatalf("expected risk hint to block command with --yes, got %v", err)
	}
}

func TestStopsOnNonZeroExit(t *testing.T) {
	exec := &fakeExec{code: 2}
	var out bytes.Buffer
	r := runner.New(runner.Options{Yes: true, Out: &out, Err: &out, Exec: exec.run})
	err := r.Run(context.Background(), []runner.Command{
		{Argv: []string{"git", "status"}},
		{Argv: []string{"git", "log"}},
	})
	if err == nil || !strings.Contains(err.Error(), "exited with status 2") {
		t.Fatalf("expected exit status error, got %v", err)
	}
	if len(exec.calls) != 1 {
		t.Fatalf("expected execution to stop after failure, got %d calls", len(exec.calls))
	}
}

func TestValidation(t *testing.T) {
	if err := runner.Validate(runner.Command{Argv: nil}); err == nil {
		t.Fatal("expected empty command error")
	}
	if err := runner.Validate(runner.Command{Argv: []string{""}}); err == nil {
		t.Fatal("expected empty executable error")
	}
	if err := runner.Validate(runner.Command{Argv: []string{"git", "x\x00y"}}); err == nil {
		t.Fatal("expected NUL byte error")
	}
	if err := runner.Validate(runner.Command{Argv: []string{"C:\\tools\\git.exe", "status"}}); err == nil {
		t.Fatal("expected path executable error")
	}
	if err := runner.Validate(runner.Command{Argv: []string{"git", "commit", "-m", "a b"}}); err != nil {
		t.Fatalf("valid command rejected: %v", err)
	}
}

func TestIsDestructive(t *testing.T) {
	cases := []struct {
		argv []string
		want bool
	}{
		{[]string{"git", "status"}, false},
		{[]string{"git", "reset", "--hard", "HEAD~1"}, true},
		{[]string{"git", "push", "--force"}, true},
		{[]string{"git", "push", "-f"}, true},
		{[]string{"git", "push", "-uf", "origin", "main"}, true},
		{[]string{"git", "push", "--force-with-lease"}, true},
		{[]string{"git", "push", "origin", "main"}, false},
		{[]string{"git", "branch", "-D", "old-feature"}, true},
		{[]string{"git", "branch", "-d", "old-feature"}, true},
		{[]string{"git", "branch", "--delete", "old-feature"}, true},
		{[]string{"git", "branch", "new-feature"}, false},
		{[]string{"git", "checkout", "--", "."}, true},
		{[]string{"git", "checkout", "--", "src/main.go"}, true},
		{[]string{"git", "checkout", "main"}, false},
		{[]string{"kubectl", "logs", "-f", "pod"}, false},
		{[]string{"curl", "-f", "https://example.com"}, false},
		{[]string{"kubectl", "delete", "pod", "web"}, true},
		{[]string{"kubectl", "get", "pods"}, false},
		{[]string{"docker", "ps", "--all"}, false},
		{[]string{"gh", "pr", "list", "--all"}, false},
		{[]string{"aws", "s3", "rm", "s3://bucket/key"}, true},
		{[]string{"gcloud", "compute", "instances", "delete", "vm-1"}, true},
		{[]string{"terraform", "destroy"}, true},
		{[]string{"terraform", "plan"}, false},
		{[]string{"curl", "-sSL", "https://example.com"}, false},
	}
	for _, tc := range cases {
		if got := runner.IsDestructive(tc.argv, nil); got != tc.want {
			t.Errorf("IsDestructive(%v) = %v, want %v", tc.argv, got, tc.want)
		}
	}
	if !runner.IsDestructive([]string{"render", "services", "suspend", "srv-1"}, []string{"destructive"}) {
		t.Error("risk hint should mark command destructive")
	}
}

func TestFormatArgv(t *testing.T) {
	got := runner.FormatArgv([]string{"git", "commit", "-m", "fix bug", "--author", `A "B"`})
	want := `git commit -m "fix bug" --author "A \"B\""`
	if got != want {
		t.Fatalf("FormatArgv = %q, want %q", got, want)
	}
}
