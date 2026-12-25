// Package flyctl implements the spellbook adapter for the Fly.io command
// line interface.
//
// Fixtures hold sanitized Cobra help output for the root command, the
// top-level commands, and their direct subcommands, keyed by command path.
// flyctl prints command groups as plain headings without colons, which the
// parser handles alongside the standard Cobra sections. Index parses the
// committed fixtures offline; Refresh re-captures them from a local binary.
package flyctl

import (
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
	"sync"
	"time"

	"spell/internal/helptext"
	"spell/internal/spellbook"
)

const (
	// ToolID is the stable spellbook identifier for flyctl.
	ToolID = "flyctl"

	toolName       = "flyctl"
	adapterVersion = "1"
	toolSummary    = "flyctl is the command line interface for Fly.io, for deploying and managing applications, machines, and databases."
	sourceKind     = "help"
	envBinary      = "SPELL_FLYCTL_BIN"
	pinnedBinary   = `C:\Users\ndgam\AppData\Local\Temp\opencode\toolbin\flyctl\flyctl.exe`

	// binaryToken is the token flyctl prints for itself in usage lines and
	// flag help on Windows; it is normalized to the tool name.
	binaryToken = "flyctl.exe"

	captureTimeout = 30 * time.Second
	captureWorkers = 6
	// maxPathLen bounds discovery: root, top-level commands, and their direct
	// subcommands.
	maxPathLen = 2
	// skipCommands are Cobra generated help commands that are not captured.
	skipCommands = "help"
)

// Adapter implements spellbook.Adapter and spellbook.Refresher for flyctl.
type Adapter struct{}

// New returns the flyctl adapter.
func New() spellbook.Adapter { return &Adapter{} }

// ID returns the stable tool identifier.
func (a *Adapter) ID() string { return ToolID }

// metaFile is the committed fixture metadata describing the captured source.
type metaFile struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Aliases        []string `json:"aliases,omitempty"`
	Summary        string   `json:"summary"`
	Version        string   `json:"version"`
	VersionOutput  string   `json:"version_output"`
	SourceKind     string   `json:"source_kind"`
	SourceRef      string   `json:"source_ref"`
	AdapterVersion string   `json:"adapter_version"`
}

// Index parses the committed fixtures and returns the flyctl spellbook data.
// It never executes the flyctl binary and never touches the network.
func (a *Adapter) Index(ctx context.Context, fixtureDir string) (spellbook.Result, error) {
	if err := ctx.Err(); err != nil {
		return spellbook.Result{}, err
	}
	meta, err := loadMeta(fixtureDir)
	if err != nil {
		return spellbook.Result{}, err
	}
	help, err := loadHelp(fixtureDir)
	if err != nil {
		return spellbook.Result{}, err
	}
	keys := make([]string, 0, len(help))
	for key := range help {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var entries []spellbook.Entry
	for _, key := range keys {
		if strings.HasPrefix(key, "#") {
			continue
		}
		text := strings.TrimSpace(help[key])
		if text == "" {
			continue
		}
		entries = append(entries, buildEntry(parsePath(key), parseDoc(text)))
	}
	if len(entries) == 0 {
		return spellbook.Result{}, errors.New("flyctl: fixtures contain no help entries")
	}

	tool := spellbook.ToolInfo{
		ID:             meta.ID,
		Name:           meta.Name,
		Aliases:        meta.Aliases,
		Summary:        meta.Summary,
		Version:        meta.Version,
		SourceKind:     meta.SourceKind,
		SourceRef:      meta.SourceRef,
		AdapterVersion: adapterVersion,
	}
	return spellbook.Result{Tool: tool, Entries: entries}, nil
}

// Refresh re-captures the flyctl help fixtures from a local binary. The
// binary path comes from SPELL_FLYCTL_BIN, falling back to the pinned path.
// The help tree is walked breadth first to the configured depth with a small
// worker pool.
func (a *Adapter) Refresh(ctx context.Context, fixtureDir string, logf func(format string, args ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	bin, err := resolveBinary()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
		return fmt.Errorf("flyctl: create fixture dir: %w", err)
	}

	logf("flyctl: reading version from %s", bin)
	versionOut, err := runCapture(ctx, []string{bin, "--version"}, captureTimeout)
	if err != nil {
		return fmt.Errorf("flyctl --version: %w", err)
	}
	version := flyctlVersion(versionOut)
	if version == "" {
		return errors.New("flyctl --version: could not parse version output")
	}

	logf("flyctl: capturing root help")
	rootOut, err := runCapture(ctx, []string{bin, "--help"}, captureTimeout)
	if err != nil {
		return fmt.Errorf("flyctl --help: %w", err)
	}
	rootText := sanitizeHelp(rootOut)
	if !strings.Contains(rootText, "Usage:") {
		return errors.New("flyctl --help: output does not look like help text")
	}
	help := map[string]string{"": rootText}

	level := [][]string{nil}
	for depth := 0; len(level) > 0; depth++ {
		logf("flyctl: capturing %d commands at depth %d", len(level), depth)
		outputs, err := captureBatch(ctx, bin, level, logf)
		if err != nil {
			return err
		}
		var next [][]string
		for i, path := range level {
			if outputs[i] == "" {
				continue
			}
			text := sanitizeHelp(outputs[i])
			help[strings.Join(path, " ")] = text
			if len(path) >= maxPathLen {
				continue
			}
			for _, child := range parseDoc(text).Commands {
				if child.Name == skipCommands {
					continue
				}
				childPath := append(append([]string{}, path...), child.Name)
				key := strings.Join(childPath, " ")
				if _, seen := help[key]; !seen {
					next = append(next, childPath)
				}
			}
		}
		sort.Slice(next, func(i, j int) bool {
			return strings.Join(next[i], " ") < strings.Join(next[j], " ")
		})
		level = next
	}

	meta := metaFile{
		ID:             ToolID,
		Name:           toolName,
		Aliases:        []string{"fly"},
		Summary:        toolSummary,
		Version:        version,
		VersionOutput:  strings.TrimSpace(versionOut),
		SourceKind:     sourceKind,
		SourceRef:      fmt.Sprintf("flyctl --help and flyctl <command> --help output, flyctl %s", version),
		AdapterVersion: adapterVersion,
	}
	if err := writeFixtures(fixtureDir, meta, help); err != nil {
		return err
	}
	logf("flyctl: wrote %d help documents (version %s)", len(help), version)
	return nil
}

// runCapture executes argv with the terminal neutral environment, a timeout,
// and stdin closed, and returns sanitized output. It mirrors
// helptext.RunCommand but shields ASCII symbol characters before the shared
// sanitizer runs. Help commands that exit non-zero still return their
// combined output because the text is usually the documented help.
func runCapture(ctx context.Context, argv []string, timeout time.Duration) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Env = helptext.DefaultEnv()
	cmd.Stdin = nil
	out, err := cmd.Output()
	if err == nil {
		return sanitizeHelp(string(out)), nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return sanitizeHelp(string(out) + "\n" + string(exitErr.Stderr)), nil
	}
	if runCtx.Err() != nil {
		return "", runCtx.Err()
	}
	return "", err
}

// resolveBinary returns the flyctl executable to capture from.
func resolveBinary() (string, error) {
	if p := strings.TrimSpace(os.Getenv(envBinary)); p != "" {
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("%s=%s: %w", envBinary, p, err)
		}
		return p, nil
	}
	if _, err := os.Stat(pinnedBinary); err != nil {
		return "", fmt.Errorf("flyctl binary not found: set %s or restore %s", envBinary, pinnedBinary)
	}
	return pinnedBinary, nil
}

// captureBatch captures help output for every path using a worker pool. A
// failed or empty capture for one command is logged and skipped; the root
// capture is handled separately and hard-fails.
func captureBatch(ctx context.Context, bin string, paths [][]string, logf func(format string, args ...any)) ([]string, error) {
	outputs := make([]string, len(paths))
	errs := make([]error, len(paths))
	sem := make(chan struct{}, captureWorkers)
	var wg sync.WaitGroup
	for i, path := range paths {
		wg.Add(1)
		go func(i int, path []string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			argv := append([]string{bin}, append(path, "--help")...)
			text, err := runCapture(ctx, argv, captureTimeout)
			switch {
			case err != nil:
				errs[i] = fmt.Errorf("%s: %w", strings.Join(path, " "), err)
			case !strings.Contains(text, "Usage:"):
				errs[i] = fmt.Errorf("%s: output does not look like help text", strings.Join(path, " "))
			default:
				outputs[i] = text
			}
		}(i, path)
	}
	wg.Wait()
	skipped := 0
	for i, err := range errs {
		if err != nil {
			skipped++
			logf("flyctl: skipping %s: %v", strings.Join(paths[i], " "), err)
		}
	}
	if skipped == len(paths) && len(paths) > 0 {
		return nil, fmt.Errorf("flyctl: every help capture in the batch failed (first error: %v)", errs[0])
	}
	return outputs, nil
}

var flyctlVersionRe = regexp.MustCompile(`version (\S+)`)

// flyctlVersion extracts the version from "flyctl.exe version 0.5.39".
func flyctlVersion(text string) string {
	if m := flyctlVersionRe.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return helptext.VersionFromText(text)
}

// flyctlWarningPrefixes are startup warning lines flyctl prints when the
// capture environment has no home directory configured; they are noise, not
// help content.
var flyctlWarningPrefixes = []string{
	"Error accessing home directory",
}

// sanitizeHelp normalizes captured output with the shared helptext rules and
// drops startup warning lines that are not help content. The binary token
// normalization happens at parse time so the version output is recorded
// exactly as printed.
func sanitizeHelp(text string) string {
	text = helptext.Sanitize(protectSymbols(text))
	text = restoreSymbols(text)
	lines := strings.Split(text, "\n")
	var out []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		drop := false
		for _, prefix := range flyctlWarningPrefixes {
			if strings.HasPrefix(trimmed, prefix) {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, line)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// symbolProtect maps ASCII symbol runes that the shared sanitizer strips as
// pictographs into the private use area so they survive sanitization. The
// affected characters are dollar signs, arithmetic and comparison symbols,
// backticks, and the pipe and tilde, all common in help text.
var symbolProtect = map[rune]rune{
	'$': '\uE024', '+': '\uE02B', '<': '\uE03C', '=': '\uE03D', '>': '\uE03E',
	'^': '\uE05E', '`': '\uE060', '|': '\uE07C', '~': '\uE07E',
}

// symbolRestore is the inverse of symbolProtect.
var symbolRestore = map[rune]rune{
	'\uE024': '$', '\uE02B': '+', '\uE03C': '<', '\uE03D': '=', '\uE03E': '>',
	'\uE05E': '^', '\uE060': '`', '\uE07C': '|', '\uE07E': '~',
}

// protectSymbols hides protected ASCII symbols from the sanitizer.
func protectSymbols(s string) string {
	return strings.Map(func(r rune) rune {
		if sub, ok := symbolProtect[r]; ok {
			return sub
		}
		return r
	}, s)
}

// restoreSymbols brings protected ASCII symbols back after sanitization.
func restoreSymbols(s string) string {
	return strings.Map(func(r rune) rune {
		if orig, ok := symbolRestore[r]; ok {
			return orig
		}
		return r
	}, s)
}

// loadMeta reads and validates the committed meta.json.
func loadMeta(fixtureDir string) (metaFile, error) {
	var meta metaFile
	data, err := os.ReadFile(filepath.Join(fixtureDir, "meta.json"))
	if err != nil {
		return meta, fmt.Errorf("flyctl: read meta.json: %w", err)
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return meta, fmt.Errorf("flyctl: parse meta.json: %w", err)
	}
	if meta.ID != ToolID {
		return meta, fmt.Errorf("flyctl: fixture metadata id %q, want %q", meta.ID, ToolID)
	}
	if meta.Name == "" || meta.Summary == "" {
		return meta, errors.New("flyctl: fixture metadata missing name or summary")
	}
	return meta, nil
}

// loadHelp reads the committed help.json, which maps command paths to help
// text. The empty key is the root command.
func loadHelp(fixtureDir string) (map[string]string, error) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "help.json"))
	if err != nil {
		return nil, fmt.Errorf("flyctl: read help.json: %w", err)
	}
	var help map[string]string
	if err := json.Unmarshal(data, &help); err != nil {
		return nil, fmt.Errorf("flyctl: parse help.json: %w", err)
	}
	if len(help) == 0 {
		return nil, errors.New("flyctl: help.json is empty")
	}
	return help, nil
}

// writeFixtures atomically writes meta.json and help.json. JSON marshaling
// sorts map keys, so help.json is deterministic for a given capture.
func writeFixtures(fixtureDir string, meta metaFile, help map[string]string) error {
	if err := writeJSONAtomic(filepath.Join(fixtureDir, "meta.json"), meta); err != nil {
		return fmt.Errorf("flyctl: write meta.json: %w", err)
	}
	if err := writeJSONAtomic(filepath.Join(fixtureDir, "help.json"), help); err != nil {
		return fmt.Errorf("flyctl: write help.json: %w", err)
	}
	return nil
}

// writeJSONAtomic writes pretty-printed JSON through a temporary file and a
// rename so readers never see a partial fixture.
func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	return nil
}

// parsePath converts a fixture key into a command path.
func parsePath(key string) []string {
	if key == "" {
		return nil
	}
	return strings.Fields(key)
}
