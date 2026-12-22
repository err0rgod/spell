package az

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"spell/internal/helptext"
)

// defaultAZPython is the pinned azure-cli installation used to capture
// fixtures: a local virtualenv with azure-cli 2.94.1. Refresh can be pointed
// at another capture binary through the SPELL_AZ_BIN environment variable
// (a python executable invoked as "<bin> -m azure.cli", or an az.bat wrapper
// executed through cmd.exe).
const defaultAZPython = `C:\Users\ndgam\AppData\Local\Temp\opencode\toolbin\az\venv\Scripts\python.exe`

// azBinEnv is the environment variable that overrides the capture binary.
const azBinEnv = "SPELL_AZ_BIN"

// helpTimeout bounds a single az invocation. az startup takes roughly one
// second; 20 seconds leaves ample headroom.
const helpTimeout = 20 * time.Second

// captureWorkers is the number of concurrent az invocations.
const captureWorkers = 5

// retryDelay waits between retries of a failed or empty help capture.
const retryDelay = 300 * time.Millisecond

// maxInvocations caps the total number of az processes started by one
// Refresh run. The plan (root, version, all top-level groups, pinned deep
// pages) stays below this bound; exceeding it fails loudly so the plan has
// to be trimmed deliberately.
const maxInvocations = 380

// refreshSummary is the tool summary written to fixtures/meta.json. The root
// az help page carries no description line, so this text documents the tool.
const refreshSummary = "Azure Command-Line Interface for managing Microsoft Azure resources."

// Refresh recaptures the az fixtures from the pinned azure-cli installation:
//
//  1. "az version" pins the CLI version recorded in meta.json.
//  2. "az --help" provides the root page and discovers every top-level
//     group and command.
//  3. Every discovered top-level group page plus the pinned deep pages from
//     plan.go are captured with bounded concurrency.
//
// Results are written atomically as fixtures/help.json and
// fixtures/meta.json. The page set is deterministic for a pinned binary;
// see plan.go for the documented coverage scope.
func (a *Adapter) Refresh(ctx context.Context, fixtureDir string, logf func(format string, args ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	bin, err := azBinary()
	if err != nil {
		return err
	}
	// Run az against an isolated, throwaway home and config directory.
	// azure-cli serializes some config and command-log writes under
	// os.path.expanduser("~") (HOME/USERPROFILE on Windows) and
	// AZURE_CONFIG_DIR. Pointing both at a temp directory outside the
	// repository guarantees Refresh never drops cache or log files into the
	// working tree and keeps concurrent captures from sharing state.
	captureRoot, err := os.MkdirTemp("", "spell-az-capture-*")
	if err != nil {
		return fmt.Errorf("az: create capture config dir: %w", err)
	}
	defer os.RemoveAll(captureRoot)
	homeDir := filepath.Join(captureRoot, "home")
	configDir := filepath.Join(captureRoot, "azure-config")
	for _, d := range []string{homeDir, configDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("az: create capture dir: %w", err)
		}
	}
	env := helptext.DefaultEnv(
		"AZURE_CORE_COLLECT_TELEMETRY=no",
		"AZURE_CORE_NO_COLOR=true",
		"AZURE_CORE_ONLY_SHOW_ERRORS=true",
		"AZURE_CLI_DISABLE_VERSION_CHECK=1",
		"AZURE_CONFIG_DIR="+configDir,
		"HOME="+homeDir,
		"USERPROFILE="+homeDir,
		"PYTHONIOENCODING=utf-8",
		"PYTHONUTF8=1",
	)

	version, err := captureVersion(ctx, bin, env)
	if err != nil {
		return fmt.Errorf("az: capture version: %w", err)
	}
	logf("az: captured version %s", version)

	rootText, err := captureHelp(ctx, bin, env, nil)
	if err != nil {
		return fmt.Errorf("az: capture root help: %w", err)
	}

	// Discover the top-level command tree from the root page itself so the
	// page list stays in sync with the pinned binary.
	rootDoc := parseHelp(rootText)
	var topGroups []string
	for _, child := range rootDoc.Children {
		topGroups = append(topGroups, child.name)
	}
	sort.Strings(topGroups)

	plan := capturePlan(topGroups)
	if invocations := len(plan) + 2; invocations > maxInvocations {
		return fmt.Errorf("az: capture plan needs %d invocations, exceeds cap %d; trim plan.go", invocations, maxInvocations)
	}
	logf("az: capturing %d pages plus root and version", len(plan))

	pages := map[string]string{"": rootText}
	failures := 0
	var mu sync.Mutex
	paths := make(chan string)
	var wg sync.WaitGroup
	for i := 0; i < captureWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range paths {
				text, err := captureHelp(ctx, bin, env, strings.Fields(p))
				mu.Lock()
				if err != nil {
					failures++
					logf("az: failed %s: %v", p, err)
				} else if strings.TrimSpace(text) == "" {
					failures++
					logf("az: empty help output for %s", p)
				} else {
					pages[p] = text
				}
				mu.Unlock()
			}
		}()
	}
	for _, p := range plan {
		select {
		case paths <- p:
		case <-ctx.Done():
			close(paths)
			return fmt.Errorf("az: refresh canceled: %w", ctx.Err())
		}
	}
	close(paths)
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("az: refresh canceled: %w", err)
	}
	if failures > 0 {
		logf("az: %d pages failed or were empty and are skipped", failures)
	}

	snapshotDate := time.Now().UTC().Format("2006-01-02")
	if err := writeFixtures(fixtureDir, pages, version, snapshotDate); err != nil {
		return err
	}
	logf("az: wrote %d pages to %s (version %s, snapshot %s)", len(pages), fixtureDir, version, snapshotDate)
	return nil
}

// azBinary resolves the capture binary from SPELL_AZ_BIN or the pinned
// default path.
func azBinary() (string, error) {
	if custom := strings.TrimSpace(os.Getenv(azBinEnv)); custom != "" {
		if _, err := os.Stat(custom); err != nil {
			return "", fmt.Errorf("az: %s=%q is not accessible: %w", azBinEnv, custom, err)
		}
		return custom, nil
	}
	if _, err := os.Stat(defaultAZPython); err != nil {
		return "", fmt.Errorf("az: pinned capture binary %s is missing and %s is not set: %w", defaultAZPython, azBinEnv, err)
	}
	return defaultAZPython, nil
}

// azVersionResponse mirrors the JSON returned by "az version".
type azVersionResponse struct {
	AzureCLI string `json:"azure-cli"`
}

// captureVersion runs "az version" and extracts the azure-cli version.
func captureVersion(ctx context.Context, bin string, env []string) (string, error) {
	out, err := runCommand(ctx, azArgv(bin, []string{"version"}), env)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("az version produced no output")
	}
	var v azVersionResponse
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &v); err != nil {
		return "", fmt.Errorf("parse az version output: %w", err)
	}
	if v.AzureCLI == "" {
		return "", fmt.Errorf("az version output has no azure-cli field")
	}
	return v.AzureCLI, nil
}

// captureHelp runs "az <path...> --help" and returns the sanitized output.
// Under machine load az can exit successfully with empty output, so calls
// are retried before the page is treated as failed.
func captureHelp(ctx context.Context, bin string, env []string, path []string) (string, error) {
	args := append(append([]string{}, path...), "--help")
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		out, err := runCommand(ctx, azArgv(bin, args), env)
		if err == nil && strings.TrimSpace(out) != "" {
			return helptext.StripAgentBlocks(out), nil
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = fmt.Errorf("empty help output")
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		time.Sleep(retryDelay)
	}
	return "", lastErr
}

// azArgv builds the process argv for one az invocation. Batch file wrappers
// cannot be executed directly on Windows and are routed through cmd.exe
// with explicit /c; python executables are called with the azure.cli module
// so no shell is involved.
func azArgv(bin string, args []string) []string {
	lower := strings.ToLower(bin)
	if runtime.GOOS == "windows" && (strings.HasSuffix(lower, ".bat") || strings.HasSuffix(lower, ".cmd")) {
		argv := make([]string, 0, len(args)+3)
		argv = append(argv, "cmd", "/c", bin)
		argv = append(argv, args...)
		return argv
	}
	argv := make([]string, 0, len(args)+3)
	argv = append(argv, bin, "-m", "azure.cli")
	argv = append(argv, args...)
	return argv
}

// writeFixtures atomically writes help.json and meta.json. Files are only
// rewritten when their content changes so repeated refreshes with an
// unchanged binary stay byte-identical.
func writeFixtures(fixtureDir string, pages map[string]string, version, snapshotDate string) error {
	if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
		return fmt.Errorf("az: create fixture dir: %w", err)
	}

	helpPath := filepath.Join(fixtureDir, helpFile)
	if err := writeIfChanged(helpPath, []byte(marshalJSON(pages))); err != nil {
		return err
	}

	meta := fixtureMeta{
		ID:             toolID,
		Name:           toolID,
		Summary:        refreshSummary,
		Version:        version,
		SourceKind:     "help",
		SourceRef:      fmt.Sprintf("azure-cli %s help output captured from the pinned local install", version),
		SnapshotDate:   snapshotDate,
		AdapterVersion: "1",
		Notes: "Captured from the pinned azure-cli install (override with SPELL_AZ_BIN). " +
			"Coverage: root page, all top-level groups, and the pinned deep pages listed in plan.go; " +
			"uncaptured commands surface as summary-only entries from parent group pages. " +
			"Flag types stay empty where az help does not state whether an argument takes a value; " +
			"bool is set only for the global no-value flags and descriptions that explicitly say so.",
	}
	metaRaw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("az: encode %s: %w", metaFile, err)
	}
	metaRaw = append(metaRaw, '\n')
	return writeIfChanged(filepath.Join(fixtureDir, metaFile), metaRaw)
}

// marshalJSON renders the help pages as deterministic indented JSON with
// sorted keys and no timestamps.
func marshalJSON(pages map[string]string) string {
	var b strings.Builder
	b.WriteString("{\n")
	keys := make([]string, 0, len(pages))
	for k := range pages {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for i, k := range keys {
		raw, err := json.Marshal(pages[k])
		if err != nil {
			// json.Marshal on a string cannot fail; guard regardless.
			continue
		}
		key, _ := json.Marshal(k)
		b.WriteString("  ")
		b.Write(key)
		b.WriteString(": ")
		b.Write(raw)
		if i < len(keys)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString("}\n")
	return b.String()
}

// writeIfChanged writes data atomically only when the file content differs.
func writeIfChanged(path string, data []byte) error {
	if existing, err := os.ReadFile(path); err == nil && string(existing) == string(data) {
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("az: write %s: %w", filepath.Base(tmp), err)
	}
	// os.Rename does not replace existing files on Windows.
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("az: replace %s: %w", filepath.Base(path), err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("az: finalize %s: %w", filepath.Base(path), err)
	}
	return nil
}
