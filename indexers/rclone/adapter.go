// Package rclone implements the spellbook adapter for rclone, the file
// synchronization tool for cloud and local storage.
//
// Fixtures hold sanitized help output keyed by command path. The root entry
// is built from `rclone help` plus the global flag reference from
// `rclone help flags` and the backend list from `rclone help backends`,
// which are stored under the special fixture keys "#flags" and "#backends".
// Index parses the committed fixtures offline; Refresh re-captures them from
// a local rclone binary.
package rclone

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
	// ToolID is the stable spellbook identifier for rclone.
	ToolID = "rclone"

	toolName       = "rclone"
	adapterVersion = "1"
	toolSummary    = "rclone is a command line tool for syncing files and directories between local storage and cloud providers."
	sourceKind     = "help"
	envBinary      = "SPELL_RCLONE_BIN"
	pinnedBinary   = `C:\Users\ndgam\AppData\Local\Temp\opencode\toolbin\rclone\rclone-v1.76.1-windows-amd64\rclone.exe`

	captureTimeout = 30 * time.Second
	captureWorkers = 6
	// maxPathLen bounds discovery to the top-level commands; rclone command
	// groups such as serve have subcommands that are not captured.
	maxPathLen = 1
	// skipCommands are help commands that are not captured.
	skipCommands = "help"

	keyFlags    = "#flags"
	keyBackends = "#backends"
)

// Adapter implements spellbook.Adapter and spellbook.Refresher for rclone.
type Adapter struct{}

// New returns the rclone adapter.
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

// Index parses the committed fixtures and returns the rclone spellbook data.
// It never executes the rclone binary and never touches the network.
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
		d := parseDoc(text)
		if key == "" {
			// The root entry carries the full global flag reference parsed
			// from the "rclone help flags" capture.
			if blob, ok := help[keyFlags]; ok && strings.TrimSpace(blob) != "" {
				d.Flags = append(d.Flags, parseGlobalFlagGroups(blob)...)
			}
		}
		entries = append(entries, buildEntry(parsePath(key), d))
	}
	if len(entries) == 0 {
		return spellbook.Result{}, errors.New("rclone: fixtures contain no help entries")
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

// Refresh re-captures the rclone help fixtures from a local binary. The
// binary path comes from SPELL_RCLONE_BIN, falling back to the pinned path.
// The root capture includes the global flag reference and backend list, and
// every top-level command help is captured with a small worker pool.
func (a *Adapter) Refresh(ctx context.Context, fixtureDir string, logf func(format string, args ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	bin, err := resolveBinary()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
		return fmt.Errorf("rclone: create fixture dir: %w", err)
	}

	logf("rclone: reading version from %s", bin)
	versionOut, err := runCapture(ctx, []string{bin, "--version"}, captureTimeout)
	if err != nil {
		return fmt.Errorf("rclone --version: %w", err)
	}
	version := rcloneVersion(versionOut)
	if version == "" {
		return errors.New("rclone --version: could not parse version output")
	}

	logf("rclone: capturing root help")
	rootOut, err := runCapture(ctx, []string{bin, "help"}, captureTimeout)
	if err != nil {
		return fmt.Errorf("rclone help: %w", err)
	}
	rootText := sanitizeHelp(rootOut)
	if !strings.Contains(rootText, "Usage:") {
		return errors.New("rclone help: output does not look like help text")
	}

	logf("rclone: capturing global flag reference and backend list")
	flagsOut, err := runCapture(ctx, []string{bin, "help", "flags"}, captureTimeout)
	if err != nil {
		return fmt.Errorf("rclone help flags: %w", err)
	}
	backendsOut, err := runCapture(ctx, []string{bin, "help", "backends"}, captureTimeout)
	if err != nil {
		return fmt.Errorf("rclone help backends: %w", err)
	}

	help := map[string]string{
		"":          rootText,
		keyFlags:    sanitizeHelp(flagsOut),
		keyBackends: sanitizeHelp(backendsOut),
	}

	var paths [][]string
	for _, c := range parseDoc(rootText).Commands {
		if c.Name == skipCommands {
			continue
		}
		paths = append(paths, []string{c.Name})
	}
	sortPaths(paths)

	logf("rclone: capturing %d commands", len(paths))
	outputs, err := captureBatch(ctx, bin, paths, logf)
	if err != nil {
		return err
	}
	for i, path := range paths {
		if outputs[i] == "" {
			continue
		}
		help[strings.Join(path, " ")] = outputs[i]
	}

	meta := metaFile{
		ID:             ToolID,
		Name:           toolName,
		Summary:        toolSummary,
		Version:        version,
		VersionOutput:  strings.TrimSpace(versionOut),
		SourceKind:     sourceKind,
		SourceRef:      fmt.Sprintf("rclone help, rclone <command> --help, rclone help flags, and rclone help backends output, rclone %s", version),
		AdapterVersion: adapterVersion,
	}
	if err := writeFixtures(fixtureDir, meta, help); err != nil {
		return err
	}
	logf("rclone: wrote %d help documents (version %s)", len(help), version)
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

// resolveBinary returns the rclone executable to capture from.
func resolveBinary() (string, error) {
	if p := strings.TrimSpace(os.Getenv(envBinary)); p != "" {
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("%s=%s: %w", envBinary, p, err)
		}
		return p, nil
	}
	if _, err := os.Stat(pinnedBinary); err != nil {
		return "", fmt.Errorf("rclone binary not found: set %s or restore %s", envBinary, pinnedBinary)
	}
	return pinnedBinary, nil
}

// captureBatch captures help output for every path using a worker pool. A
// failed or empty capture for one command is logged and skipped.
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
			logf("rclone: skipping %s: %v", strings.Join(paths[i], " "), err)
		}
	}
	if skipped == len(paths) && len(paths) > 0 {
		return nil, fmt.Errorf("rclone: every help capture in the batch failed (first error: %v)", errs[0])
	}
	return outputs, nil
}

// sortPaths orders command paths by their joined key for deterministic
// capture order.
func sortPaths(paths [][]string) {
	sort.Slice(paths, func(i, j int) bool {
		return strings.Join(paths[i], " ") < strings.Join(paths[j], " ")
	})
}

var rcloneVersionRe = regexp.MustCompile(`(?m)^rclone v(\S+)`)

// rcloneVersion extracts the version from "rclone v1.76.1".
func rcloneVersion(text string) string {
	if m := rcloneVersionRe.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return helptext.VersionFromText(text)
}

// sanitizeHelp normalizes captured output with the shared helptext rules.
func sanitizeHelp(text string) string {
	return restoreSymbols(helptext.Sanitize(protectSymbols(text)))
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
		return meta, fmt.Errorf("rclone: read meta.json: %w", err)
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return meta, fmt.Errorf("rclone: parse meta.json: %w", err)
	}
	if meta.ID != ToolID {
		return meta, fmt.Errorf("rclone: fixture metadata id %q, want %q", meta.ID, ToolID)
	}
	if meta.Name == "" || meta.Summary == "" {
		return meta, errors.New("rclone: fixture metadata missing name or summary")
	}
	return meta, nil
}

// loadHelp reads the committed help.json, which maps command paths to help
// text. The empty key is the root command; keys prefixed with "#" hold
// root-level reference captures.
func loadHelp(fixtureDir string) (map[string]string, error) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "help.json"))
	if err != nil {
		return nil, fmt.Errorf("rclone: read help.json: %w", err)
	}
	var help map[string]string
	if err := json.Unmarshal(data, &help); err != nil {
		return nil, fmt.Errorf("rclone: parse help.json: %w", err)
	}
	if len(help) == 0 {
		return nil, errors.New("rclone: help.json is empty")
	}
	return help, nil
}

// writeFixtures atomically writes meta.json and help.json. JSON marshaling
// sorts map keys, so help.json is deterministic for a given capture.
func writeFixtures(fixtureDir string, meta metaFile, help map[string]string) error {
	if err := writeJSONAtomic(filepath.Join(fixtureDir, "meta.json"), meta); err != nil {
		return fmt.Errorf("rclone: write meta.json: %w", err)
	}
	if err := writeJSONAtomic(filepath.Join(fixtureDir, "help.json"), help); err != nil {
		return fmt.Errorf("rclone: write help.json: %w", err)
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
