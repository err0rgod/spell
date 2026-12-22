package curl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"spell/internal/helptext"
)

// Refresh limits. Each help command gets a generous timeout.
const (
	refreshTimeout = 20 * time.Second
)

// Refresh recaptures the curl fixtures from a local binary and rewrites the
// fixture files. The binary is taken from SPELL_CURL_BIN when set, otherwise
// from PATH. The captured root text combines the version output, the usage
// line, and the full "curl --help all" option list. Fixtures are written
// atomically.
func (a *Adapter) Refresh(ctx context.Context, fixtureDir string, logf func(string, ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	bin, err := resolveBinary(envBinary, toolName)
	if err != nil {
		return fmt.Errorf("resolve curl binary: %w", err)
	}
	versionText, version, err := captureVersion(ctx, bin)
	if err != nil {
		return fmt.Errorf("capture curl version: %w", err)
	}
	usageLine, err := captureUsageLine(ctx, bin)
	if err != nil {
		return fmt.Errorf("capture curl usage line: %w", err)
	}
	helpAll, ok := capture(ctx, bin, []string{"--help", "all"})
	if !ok {
		return fmt.Errorf("no output from curl --help all")
	}
	parts := []string{versionText}
	if usageLine != "" {
		parts = append(parts, usageLine)
	}
	parts = append(parts, helpAll)
	texts := map[string]string{"": strings.Join(parts, "\n\n")}
	meta := metaFile{
		ID:             toolID,
		Name:           toolName,
		Summary:        toolSummary,
		Version:        version,
		SourceKind:     sourceKind,
		SourceRef:      sourceRef,
		AdapterVersion: adapterVersion,
	}
	if err := writeFixtures(fixtureDir, meta, texts); err != nil {
		return fmt.Errorf("write curl fixtures: %w", err)
	}
	logf("curl: wrote root help text (version %s, %d bytes)", version, len(texts[""]))
	return nil
}

// resolveBinary returns the binary path from the environment override or PATH.
func resolveBinary(envKey, name string) (string, error) {
	if override := strings.TrimSpace(os.Getenv(envKey)); override != "" {
		if _, err := exec.LookPath(override); err != nil {
			return "", fmt.Errorf("%s=%q is not executable: %w", envKey, override, err)
		}
		return override, nil
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("find %q on PATH: %w", name, err)
	}
	return path, nil
}

// runCapture executes argv with stdin closed and returns the raw combined
// output without sanitizing. It mirrors helptext.RunCommand but keeps the
// raw bytes so sanitizeHelp can protect ASCII symbol characters before
// helptext.Sanitize would replace them. Help commands that exit non-zero
// still return their output so captures stay tolerant of such tools.
func runCapture(ctx context.Context, argv []string, env []string, timeout time.Duration) (string, bool, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Env = env
	cmd.Stdin = nil
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return string(out) + "\n" + string(exitErr.Stderr), true, nil
		}
		if runCtx.Err() != nil {
			return "", false, runCtx.Err()
		}
		return "", false, err
	}
	return string(out), true, nil
}

// captureVersion runs "curl --version" and returns the sanitized text plus
// the extracted version number.
func captureVersion(ctx context.Context, bin string) (string, string, error) {
	text, ok := capture(ctx, bin, []string{"--version"})
	if !ok {
		return "", "", fmt.Errorf("no output from curl --version")
	}
	version := strings.Trim(helptext.VersionFromText(text), ",;")
	if version == "" {
		return "", "", fmt.Errorf("no version number found in curl --version output")
	}
	return text, version, nil
}

// captureUsageLine extracts the "Usage: curl [options...] <url>" line from
// the short help output. The full option list does not contain a usage line.
func captureUsageLine(ctx context.Context, bin string) (string, error) {
	text, ok := capture(ctx, bin, []string{"--help"})
	if !ok {
		return "", nil
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "Usage:") {
			return strings.TrimSpace(line), nil
		}
	}
	return "", nil
}

// capture runs one curl invocation with the refresh environment and returns
// the sanitized output.
func capture(ctx context.Context, bin string, args []string) (string, bool) {
	argv := make([]string, 0, len(args)+1)
	argv = append(argv, bin)
	argv = append(argv, args...)
	raw, ok, err := runCapture(ctx, argv, refreshEnv(), refreshTimeout)
	if err != nil || !ok {
		return "", false
	}
	out := helptext.StripAgentBlocks(sanitizeHelp(raw))
	if strings.TrimSpace(out) == "" {
		return "", false
	}
	return out, true
}

// refreshEnv inherits the process environment and overrides the terminal
// related variables so captured help is color free and deterministic.
func refreshEnv() []string {
	return append(os.Environ(), helptext.DefaultEnv()...)
}

// writeFixtures writes meta.json and help.json atomically. encoding/json
// sorts map keys, so the help text document is deterministic.
func writeFixtures(fixtureDir string, meta metaFile, texts map[string]string) error {
	if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
		return err
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	helpBytes, err := json.MarshalIndent(texts, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(fixtureDir, "meta.json"), metaBytes); err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(fixtureDir, "help.json"), helpBytes)
}

// writeFileAtomic writes data through a temporary file and a rename so a
// crash never leaves a truncated fixture behind.
func writeFileAtomic(target string, data []byte) error {
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}
