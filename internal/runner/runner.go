// Package runner displays proposed commands, asks for confirmation, guards
// destructive operations, and executes commands directly as argv without a
// shell.
package runner

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// Command is one proposed command step.
type Command struct {
	// Argv is the exact argument vector. Argv[0] is the executable. It is
	// passed directly to the operating system and never interpreted by a
	// shell.
	Argv []string
	// Explanation tells the user what the command does before it runs.
	Explanation string
	// Destructive marks a command that deletes, overwrites, or otherwise
	// risks data. It is combined with deterministic checks on Argv and
	// RiskHints.
	Destructive bool
	// RiskHints carries spellbook risk hints such as "destructive".
	RiskHints []string
	// Tool is the canonical spellbook tool ID, when known.
	Tool string
	// EntryID is the spellbook entry the command was derived from, when known.
	EntryID string
}

// Options configures a Runner.
type Options struct {
	// Yes skips confirmation for non-destructive commands. It never allows a
	// destructive command unless AllowDestructive is also set.
	Yes bool
	// AllowDestructive permits destructive commands to run with Yes. In
	// interactive mode destructive commands still require typing "yes".
	AllowDestructive bool
	// In is the source of confirmation answers. Defaults to os.Stdin.
	In io.Reader
	// Out receives command displays and prompts. Defaults to os.Stdout.
	Out io.Writer
	// Err receives command stderr and diagnostics. Defaults to os.Stderr.
	Err io.Writer
	// Stdin is connected to each executed command's standard input. Defaults
	// to nil, which gives the command an empty input stream.
	Stdin io.Reader
	// Exec overrides process execution. It is used by tests. The returned
	// exit code is reported to the caller; a non-zero code is treated as a
	// command failure.
	Exec func(ctx context.Context, argv []string, stdin io.Reader, stdout, stderr io.Writer) (int, error)
}

// Runner executes proposed commands according to the confirmation policy.
type Runner struct {
	opts Options
	mu   sync.Mutex
	in   *bufio.Reader
}

// New creates a Runner. Zero-valued options fall back to standard streams.
func New(opts Options) *Runner {
	if opts.In == nil {
		opts.In = os.Stdin
	}
	if opts.Out == nil {
		opts.Out = os.Stdout
	}
	if opts.Err == nil {
		opts.Err = os.Stderr
	}
	if opts.Exec == nil {
		opts.Exec = execCommand
	}
	return &Runner{opts: opts}
}

// ErrBlocked is returned when a destructive command is rejected by policy.
var ErrBlocked = errors.New("destructive command blocked")

// ErrDeclined is returned when the user declines to run a command.
var ErrDeclined = errors.New("command declined")

// destructiveVerbs are path tokens that strongly indicate a destructive
// command. The spellbook supplies additional risk hints; this list is the
// runner's independent guard that works even when hints are missing.
var destructiveVerbs = map[string]struct{}{
	"delete": {}, "del": {}, "rm": {}, "remove": {}, "destroy": {}, "terminate": {},
	"purge": {}, "drop": {}, "erase": {}, "wipe": {}, "prune": {}, "uninstall": {},
	"teardown": {}, "deprovision": {}, "reset": {}, "clean": {}, "kill": {}, "drain": {},
	"revoke": {}, "disable": {}, "detach": {},
}

// destructiveFlags are flags that make an otherwise safe command risky.
var destructiveFlags = map[string]struct{}{
	"force": {}, "hard": {}, "all": {}, "delete": {}, "purge": {}, "prune": {},
	"cascade": {}, "recursive": {}, "no-preserve-root": {}, "overwrite": {},
}

// IsDestructive reports whether a command should be treated as destructive
// based on risk hints, the command path, and known risky flags. Only path
// tokens before the first flag or operand-like token are inspected as verbs,
// except for two-word tools where the verb follows a namespace (for example
// "aws s3 rm" or "gcloud compute instances delete").
func IsDestructive(argv []string, riskHints []string) bool {
	for _, h := range riskHints {
		if strings.EqualFold(strings.TrimSpace(h), "destructive") {
			return true
		}
	}
	if len(argv) == 0 {
		return false
	}
	if gitIsDestructive(argv) {
		return true
	}
	// Inspect non-flag tokens. A token that looks like a value (contains a
	// path separator, dot, or starts with a dash) stops the scan of the verb
	// sequence.
	for i := 1; i < len(argv); i++ {
		tok := argv[i]
		if strings.HasPrefix(tok, "-") {
			name := strings.TrimLeft(tok, "-")
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				name = name[:eq]
			}
			if _, risky := destructiveFlags[strings.ToLower(name)]; risky {
				// --all is only risky on commands that are already mutating;
				// as a standalone signal it is too broad (for example
				// "docker ps --all" or "gh pr list --all"). Other risky flags
				// such as --force and --hard are strong signals.
				if strings.EqualFold(name, "all") {
					continue
				}
				return true
			}
			continue
		}
		lower := strings.ToLower(tok)
		if _, risky := destructiveVerbs[lower]; risky {
			return true
		}
		if strings.ContainsAny(tok, `/\`) || strings.Contains(tok, ".") {
			// Likely a file path or identifier operand; stop looking for verbs.
			break
		}
		if i > 6 {
			break
		}
	}
	return false
}

// gitIsDestructive catches destructive git invocations whose short flags or
// argument layout the generic verb/flag scan cannot safely recognize without
// affecting unrelated tools. In particular -f on git push, -d/-D on git
// branch, and the "--" path separator on git checkout are destructive here
// but are ordinary flags in other commands.
func gitIsDestructive(argv []string) bool {
	if len(argv) < 2 || !strings.EqualFold(filepathBase(argv[0]), "git") {
		return false
	}
	command := ""
	args := make([]string, 0, len(argv)-1)
	for i := 1; i < len(argv); i++ {
		tok := argv[i]
		if tok == "-C" || tok == "-c" || tok == "--git-dir" || tok == "--work-tree" || tok == "--namespace" {
			i++
			continue
		}
		if strings.HasPrefix(tok, "-") {
			args = append(args, tok)
			continue
		}
		command = strings.ToLower(tok)
		args = append(args, argv[i+1:]...)
		break
	}
	switch command {
	case "push":
		return gitHasLongFlag(args, "force", "force-with-lease", "force-if-includes") ||
			gitHasShortFlag(args, "f")
	case "branch":
		return gitHasLongFlag(args, "delete") || gitHasShortFlag(args, "d", "D")
	case "checkout":
		for _, arg := range args {
			if arg == "--" {
				return true
			}
		}
	}
	return false
}

// filepathBase returns the final path component of a binary name without
// importing filepath into the hot runner path.
func filepathBase(name string) string {
	name = strings.TrimSpace(name)
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	return strings.TrimSuffix(strings.ToLower(name), ".exe")
}

func gitHasLongFlag(args []string, names ...string) bool {
	for _, arg := range args {
		if !strings.HasPrefix(arg, "--") {
			continue
		}
		name := strings.TrimPrefix(arg, "--")
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			name = name[:eq]
		}
		for _, want := range names {
			if name == want {
				return true
			}
		}
	}
	return false
}

func gitHasShortFlag(args []string, letters ...string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "--") || len(arg) < 2 {
			continue
		}
		for _, letter := range letters {
			if strings.Contains(arg[1:], letter) {
				return true
			}
		}
	}
	return false
}

// PlanError describes why a proposed command cannot be run.
type PlanError struct {
	Index int
	Argv  []string
	Err   error
}

// Error implements error.
func (e *PlanError) Error() string {
	return fmt.Sprintf("step %d (%s): %v", e.Index+1, FormatArgv(e.Argv), e.Err)
}

// Unwrap supports errors.Is and errors.As.
func (e *PlanError) Unwrap() error { return e.Err }

// Validate checks a proposed command for basic structural safety.
func Validate(c Command) error {
	if len(c.Argv) == 0 {
		return errors.New("empty command")
	}
	for i, a := range c.Argv {
		if strings.ContainsRune(a, 0) {
			return fmt.Errorf("argument %d contains a NUL byte", i)
		}
	}
	exe := strings.TrimSpace(c.Argv[0])
	if exe == "" {
		return errors.New("empty executable")
	}
	if strings.ContainsAny(exe, `/\`) {
		return fmt.Errorf("executable %q must be a tool name, not a path", exe)
	}
	if strings.ContainsAny(exe, " \t") {
		return fmt.Errorf("executable %q must not contain whitespace", exe)
	}
	return nil
}

// Run presents and executes commands one at a time. Each command is displayed
// with its explanation and confirmed before it runs. Execution stops at the
// first declined, blocked, or failed command.
func (r *Runner) Run(ctx context.Context, cmds []Command) error {
	if len(cmds) == 0 {
		return errors.New("no commands to run")
	}
	for i, c := range cmds {
		if err := Validate(c); err != nil {
			return &PlanError{Index: i, Argv: c.Argv, Err: err}
		}
	}
	for i, c := range cmds {
		destructive := c.Destructive || IsDestructive(c.Argv, c.RiskHints)
		r.display(i, len(cmds), c, destructive)
		if err := r.confirm(i, c, destructive); err != nil {
			return &PlanError{Index: i, Argv: c.Argv, Err: err}
		}
		code, err := r.opts.Exec(ctx, c.Argv, r.opts.Stdin, r.opts.Out, r.opts.Err)
		if err != nil {
			if ctx.Err() != nil {
				return &PlanError{Index: i, Argv: c.Argv, Err: ctx.Err()}
			}
			return &PlanError{Index: i, Argv: c.Argv, Err: fmt.Errorf("run %s: %w", c.Argv[0], err)}
		}
		if code != 0 {
			return &PlanError{Index: i, Argv: c.Argv, Err: fmt.Errorf("command exited with status %d", code)}
		}
	}
	return nil
}

func (r *Runner) display(index, total int, c Command, destructive bool) {
	prefix := ""
	if total > 1 {
		prefix = fmt.Sprintf("[%d/%d] ", index+1, total)
	}
	fmt.Fprintf(r.opts.Out, "\n%s$ %s\n", prefix, FormatArgv(c.Argv))
	if c.Explanation != "" {
		for _, line := range strings.Split(strings.TrimSpace(c.Explanation), "\n") {
			fmt.Fprintf(r.opts.Out, "  %s\n", strings.TrimSpace(line))
		}
	}
	if destructive {
		fmt.Fprintln(r.opts.Out, "  WARNING: this command is marked as destructive and may delete or overwrite data.")
	}
}

func (r *Runner) confirm(index int, c Command, destructive bool) error {
	if destructive {
		if r.opts.Yes {
			if r.opts.AllowDestructive {
				return nil
			}
			return fmt.Errorf("%w: refusing to run a destructive command with --yes; pass --allow-destructive to permit it", ErrBlocked)
		}
		fmt.Fprint(r.opts.Out, "Type 'yes' to run this destructive command, or press Enter to cancel: ")
		answer, err := r.readLine()
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("read confirmation: %w", err)
		}
		if strings.TrimSpace(answer) != "yes" {
			return ErrDeclined
		}
		return nil
	}
	if r.opts.Yes {
		return nil
	}
	fmt.Fprint(r.opts.Out, "Run this command? [y/N]: ")
	answer, err := r.readLine()
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("read confirmation: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return nil
	default:
		return ErrDeclined
	}
}

func (r *Runner) readLine() (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.in == nil {
		r.in = bufio.NewReader(r.opts.In)
	}
	line, err := r.in.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return line, nil
}

// execCommand runs argv directly, without a shell.
func execCommand(ctx context.Context, argv []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return 1, err
}

// FormatArgv renders an argument vector as a readable command line, quoting
// arguments that contain whitespace or shell-significant characters.
func FormatArgv(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = quoteArg(a)
	}
	return strings.Join(parts, " ")
}

func quoteArg(a string) string {
	if a == "" {
		return `""`
	}
	if !strings.ContainsAny(a, " \t\n\"'\\$`&|;<>()*?[]{}!") {
		return a
	}
	if !strings.ContainsAny(a, `"'`) && !strings.ContainsAny(a, "\n") {
		return `"` + a + `"`
	}
	escaped := strings.ReplaceAll(a, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	escaped = strings.ReplaceAll(escaped, "\n", `\n`)
	return `"` + escaped + `"`
}
