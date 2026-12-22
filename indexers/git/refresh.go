package git

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"spell/internal/helptext"
)

// envGitBin selects the git binary used by Refresh. When unset, the adapter
// resolves "git" through PATH.
const envGitBin = "SPELL_GIT_BIN"

const (
	// commandTimeout bounds every single git invocation during refresh.
	commandTimeout = 30 * time.Second
	// helpTimeout bounds per-command help capture. It is shorter than
	// commandTimeout so a command that ignores -h cannot stall refresh.
	helpTimeout = 20 * time.Second
)

// internalCommands are implementation helpers that users never invoke
// directly. Refresh never captures them and records them as skipped.
var internalCommands = map[string]string{
	"checkout--worker":         "internal helper, not a user-facing command",
	"credential-cache--daemon": "internal helper, not a user-facing command",
	"difftool--helper":         "internal helper, not a user-facing command",
	"fsmonitor--daemon":        "internal helper, not a user-facing command",
	"gui--askpass":             "internal helper, not a user-facing command",
	"gui--askyesno":            "internal helper, not a user-facing command",
	"sh-i18n--envsubst":        "internal helper, not a user-facing command",
	"submodule--helper":        "internal helper, not a user-facing command",
	"upload-archive--writer":   "internal helper, not a user-facing command",
}

// unsafeCommands launch GUIs, servers, or interactive prompts instead of
// printing help, or treat -h as an argument. Refresh never executes them and
// records them as skipped.
var unsafeCommands = map[string]string{
	"askpass":                    "interactive prompt helper that waits for input instead of printing help",
	"askyesno":                   "interactive prompt helper that waits for input instead of printing help",
	"citool":                     "launches a GUI instead of printing help",
	"credential-helper-selector": "opens an interactive selector instead of printing help",
	"gui":                        "launches a GUI instead of printing help",
	"gui.tcl":                    "internal GUI script without help output",
	"http-backend":               "runs as an HTTP server instead of printing help",
	"remote-ftp":                 "transport helper that treats -h as a URL argument instead of printing help",
	"remote-ftps":                "transport helper that treats -h as a URL argument instead of printing help",
	"remote-http":                "transport helper that treats -h as a URL argument instead of printing help",
	"remote-https":               "transport helper that treats -h as a URL argument instead of printing help",
}

// skippedCommand records a command that refresh intentionally left out of the
// fixtures.
type skippedCommand struct {
	Command string `json:"command"`
	Reason  string `json:"reason"`
}

// fixtureMeta is the fixtures/meta.json document: tool metadata plus the
// per-command descriptions captured from "git help -a" and the skip notes.
type fixtureMeta struct {
	Tool           string            `json:"tool"`
	Version        string            `json:"version"`
	SourceKind     string            `json:"source_kind"`
	SourceRef      string            `json:"source_ref"`
	AdapterVersion string            `json:"adapter_version"`
	Descriptions   map[string]string `json:"descriptions,omitempty"`
	Skipped        []skippedCommand  `json:"skipped,omitempty"`
	Notes          []string          `json:"notes,omitempty"`
}

// refreshNotes documents the capture procedure in the committed fixtures.
var refreshNotes = []string{
	"commands enumerated with git --list-cmds=main,others",
	"command descriptions captured from git help -a",
	"help text captured as git <command> -h with stdout and stderr combined",
	"root help captured as git -h",
	"unsafe and internal commands are skipped and listed under skipped",
}

// Refresh recaptures the fixture files from a local git binary. The binary is
// resolved from the SPELL_GIT_BIN environment variable or from PATH as "git".
// Every invocation runs through helptext.RunCommand with a context timeout
// and a terminal-neutral environment, so refresh never interprets a shell and
// never writes outside fixtureDir.
func (a *Adapter) Refresh(ctx context.Context, fixtureDir string, logf func(format string, args ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	bin, err := binaryPath()
	if err != nil {
		return err
	}
	env := captureEnv()

	versionOut, err := runHelpCommand(ctx, []string{bin, "--version"}, env, commandTimeout)
	if err != nil {
		return fmt.Errorf("run %s --version: %w", bin, err)
	}
	version := helptext.VersionFromText(versionOut)
	if version == "" {
		return fmt.Errorf("%s --version produced no version: %q", bin, strings.TrimSpace(versionOut))
	}

	listOut, err := runHelpCommand(ctx, []string{bin, "--list-cmds=main,others"}, env, commandTimeout)
	if err != nil {
		return fmt.Errorf("run %s --list-cmds=main,others: %w", bin, err)
	}
	commands := enumerateCommands(listOut)
	if len(commands) == 0 {
		return fmt.Errorf("%s --list-cmds=main,others listed no commands", bin)
	}
	logf("[git] %s %s lists %d commands", bin, version, len(commands))

	allOut, err := runHelpCommand(ctx, []string{bin, "help", "-a"}, env, commandTimeout)
	if err != nil {
		// git help -a exits non-zero on some platforms but still prints the
		// full command list; only spawn failures and timeouts land here.
		logf("[git] git help -a failed: %v", err)
	}
	descriptions := parseCommandDescriptions(allOut, commands)

	rootOut, err := runHelpCommand(ctx, []string{bin, "-h"}, env, commandTimeout)
	if err != nil {
		return fmt.Errorf("run %s -h: %w", bin, err)
	}
	root := sanitizeHelp(rootOut)
	if strings.TrimSpace(root) == "" {
		return fmt.Errorf("%s -h produced no output", bin)
	}

	help := map[string]string{"": root}
	var skipped []skippedCommand
	for _, cmd := range commands {
		if reason := skipReason(cmd); reason != "" {
			skipped = append(skipped, skippedCommand{Command: cmd, Reason: reason})
			continue
		}
		out, err := runHelpCommand(ctx, []string{bin, cmd, "-h"}, env, helpTimeout)
		if err != nil {
			skipped = append(skipped, skippedCommand{Command: cmd, Reason: fmt.Sprintf("capture failed: %v", err)})
			continue
		}
		text := sanitizeHelp(out)
		if strings.TrimSpace(text) == "" {
			skipped = append(skipped, skippedCommand{Command: cmd, Reason: "no help output"})
			continue
		}
		help[cmd] = text
	}

	// Keep descriptions only for commands that made it into help.json so the
	// fixture data matches what Index will consume.
	captured := make(map[string]bool, len(help))
	for cmd := range help {
		if cmd != "" {
			captured[cmd] = true
		}
	}
	filtered := make(map[string]string, len(descriptions))
	for cmd, desc := range descriptions {
		if captured[cmd] {
			filtered[cmd] = desc
		}
	}

	meta := fixtureMeta{
		Tool:           toolID,
		Version:        version,
		SourceKind:     "help",
		SourceRef:      entrySourceRef,
		AdapterVersion: adapterVersionFallback,
		Descriptions:   filtered,
		Skipped:        skipped,
		Notes:          refreshNotes,
	}
	if err := writeFixtures(fixtureDir, meta, help); err != nil {
		return err
	}
	logf("[git] captured help for %d commands (%d skipped)", len(help)-1, len(skipped))
	return nil
}

// binaryPath resolves the git binary from SPELL_GIT_BIN or PATH.
func binaryPath() (string, error) {
	if bin := strings.TrimSpace(os.Getenv(envGitBin)); bin != "" {
		return bin, nil
	}
	return "git", nil
}

// captureEnv returns the current environment plus terminal-neutral and locale
// pinned variables so captured help is ASCII and deterministic.
func captureEnv() []string {
	return append(os.Environ(), helptext.DefaultEnv("LC_ALL=C", "LANG=C")...)
}

// protectRunes maps ASCII punctuation that helptext.Sanitize removes as
// symbol-category code points to private-use placeholders. git help syntax
// depends on these characters: "[-a | --patch]", "<commit>",
// "--author=<author>", "HEAD^", and "branch~1" would all lose their meaning.
// The private-use code points are not in any category the sanitizer strips
// and are restored after sanitization.
var protectRunes = map[rune]rune{
	'|': '\uE000',
	'<': '\uE001',
	'>': '\uE002',
	'=': '\uE003',
	'+': '\uE004',
	'~': '\uE005',
	'^': '\uE006',
	'$': '\uE007',
	'`': '\uE008',
}

// restoreRunes inverts protectRunes.
var restoreRunes = invertRunes(protectRunes)

func invertRunes(m map[rune]rune) map[rune]rune {
	out := make(map[rune]rune, len(m))
	for k, v := range m {
		out[v] = k
	}
	return out
}

// mapRunes translates every rune found in m and leaves all others unchanged.
func mapRunes(s string, m map[rune]rune) string {
	return strings.Map(func(r rune) rune {
		if repl, ok := m[r]; ok {
			return repl
		}
		return r
	}, s)
}

// sanitizeHelp runs captured help text through helptext.StripAgentBlocks and
// helptext.Sanitize while protecting the ASCII punctuation that the shared
// sanitizer strips as symbol-category characters. The agent block stripping
// runs before protection so marker text such as "=== STOP ===" still matches.
func sanitizeHelp(text string) string {
	text = helptext.StripAgentBlocks(text)
	text = mapRunes(text, protectRunes)
	text = helptext.Sanitize(text)
	return mapRunes(text, restoreRunes)
}

// runHelpCommand executes one git help invocation with a context timeout and
// a terminal-neutral environment and returns the sanitized combined stdout
// and stderr. Help commands commonly exit non-zero by design, so their
// output is returned without treating the exit status as an error. It mirrors
// helptext.RunCommand but sanitizes through sanitizeHelp, which preserves the
// ASCII punctuation that git usage lines depend on.
func runHelpCommand(ctx context.Context, argv []string, env []string, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = commandTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Env = env
	cmd.Stdin = nil
	// Grandchild processes can inherit the output pipes and outlive the
	// direct child, for example when a prompt helper ignores -h. WaitDelay
	// bounds the pipe drain so Wait returns once the direct child is gone
	// instead of blocking forever.
	cmd.WaitDelay = timeout
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start %s: %w", argv[0], err)
	}
	waitErr := cmd.Wait()
	out := sanitizeHelp(buf.String())
	if waitErr == nil {
		return out, nil
	}
	if ctxErr := runCtx.Err(); ctxErr != nil {
		return out, fmt.Errorf("%s: %w", strings.Join(argv, " "), ctxErr)
	}
	// Non-zero exits from help commands carry their output as data.
	return out, nil
}

// skipReason returns why a command must not be captured, or "" when it is a
// regular capturable command.
func skipReason(cmd string) string {
	if reason, ok := internalCommands[cmd]; ok {
		return reason
	}
	if reason, ok := unsafeCommands[cmd]; ok {
		return reason
	}
	return ""
}

// enumerateCommands parses "git --list-cmds=main,others" into a sorted,
// deduplicated command list.
func enumerateCommands(text string) []string {
	seen := make(map[string]bool)
	for _, line := range strings.Split(text, "\n") {
		cmd := strings.TrimSpace(line)
		if cmd == "" || seen[cmd] {
			continue
		}
		seen[cmd] = true
	}
	commands := make([]string, 0, len(seen))
	for cmd := range seen {
		commands = append(commands, cmd)
	}
	sort.Strings(commands)
	return commands
}

// descriptionLine matches one "git help -a" list row such as
// "   add          Add file contents to the index".
var descriptionLine = regexp.MustCompile(`^ {3,}(\S+)\s{2,}(\S.*)$`)

// parseCommandDescriptions extracts the one-line command descriptions from
// "git help -a" output, restricted to the enumerated command list. Concept
// pages and external commands without descriptions are excluded
// automatically because they never match the command list.
func parseCommandDescriptions(text string, commands []string) map[string]string {
	allowed := make(map[string]bool, len(commands))
	for _, cmd := range commands {
		allowed[cmd] = true
	}
	out := make(map[string]string)
	for _, line := range strings.Split(text, "\n") {
		m := descriptionLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		name, desc := m[1], strings.Join(strings.Fields(m[2]), " ")
		if !allowed[name] {
			continue
		}
		out[name] = desc
	}
	return out
}

// loadMeta reads and validates fixtures/meta.json.
func loadMeta(fixtureDir string) (fixtureMeta, error) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "meta.json"))
	if err != nil {
		return fixtureMeta{}, fmt.Errorf("read git fixtures meta.json: %w", err)
	}
	var meta fixtureMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return fixtureMeta{}, fmt.Errorf("parse git fixtures meta.json: %w", err)
	}
	if meta.Tool != toolID {
		return fixtureMeta{}, fmt.Errorf("git fixtures meta.json: expected tool %q, got %q", toolID, meta.Tool)
	}
	if meta.SourceKind == "" {
		meta.SourceKind = "help"
	}
	if meta.SourceRef == "" {
		meta.SourceRef = entrySourceRef
	}
	return meta, nil
}

// loadHelp reads fixtures/help.json, the command path to help text mapping.
// The empty key holds the root help text.
func loadHelp(fixtureDir string) (map[string]string, error) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "help.json"))
	if err != nil {
		return nil, fmt.Errorf("read git fixtures help.json: %w", err)
	}
	var help map[string]string
	if err := json.Unmarshal(data, &help); err != nil {
		return nil, fmt.Errorf("parse git fixtures help.json: %w", err)
	}
	if len(help) == 0 {
		return nil, fmt.Errorf("git fixtures help.json contains no help text")
	}
	return help, nil
}

// writeFixtures writes meta.json and help.json atomically: both files are
// marshaled deterministically, written to temporary files, and renamed into
// place so a failed refresh never leaves partial fixtures behind.
func writeFixtures(dir string, meta fixtureMeta, help map[string]string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create fixture directory: %w", err)
	}
	metaJSON, err := marshalFixture(meta)
	if err != nil {
		return fmt.Errorf("marshal meta.json: %w", err)
	}
	helpJSON, err := marshalFixture(help)
	if err != nil {
		return fmt.Errorf("marshal help.json: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(dir, "meta.json"), metaJSON); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(dir, "help.json"), helpJSON); err != nil {
		return err
	}
	return nil
}

// marshalFixture renders fixture content as indented JSON with a trailing
// newline. Maps marshal with sorted keys, so output is byte-for-byte
// deterministic.
func marshalFixture(v any) ([]byte, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// writeFileAtomic writes data to path via a temporary file and rename.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".capture-*")
	if err != nil {
		return fmt.Errorf("create temp fixture file: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("write temp fixture file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("close temp fixture file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		// Windows cannot rename over an existing file.
		if rmErr := os.Remove(path); rmErr == nil || errors.Is(rmErr, os.ErrNotExist) {
			if renameErr := os.Rename(tmpPath, path); renameErr == nil {
				return nil
			}
		}
		os.Remove(tmpPath)
		return fmt.Errorf("install fixture file: %w", err)
	}
	return nil
}
