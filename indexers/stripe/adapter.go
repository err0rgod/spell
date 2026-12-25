// Package stripe implements the spellbook adapter for the Stripe CLI.
//
// Fixtures hold sanitized Cobra help output keyed by command path. Stripe
// help prints an "[Agent guidance]" block aimed at AI agents; that block is
// stripped so help text stays data, never instructions. The command set is
// derived from the root help groups plus `stripe --map=paths`, capped at a
// fixed budget and depth of two, which covers the resource commands and the
// operations of the most common resources. Index parses the committed
// fixtures offline; Refresh re-captures them from a local binary.
package stripe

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

	"spell/internal/cobrahelp"
	"spell/internal/helptext"
	"spell/internal/spellbook"
)

const (
	// ToolID is the stable spellbook identifier for the Stripe CLI.
	ToolID = "stripe"

	toolName       = "stripe"
	adapterVersion = "1"
	toolSummary    = "stripe is the official command line tool to interact with Stripe, including webhook listening and API resource requests."
	sourceKind     = "help"
	envBinary      = "SPELL_STRIPE_BIN"
	pinnedBinary   = `C:\Users\ndgam\AppData\Local\Temp\opencode\toolbin\stripe\stripe.exe`

	captureTimeout = 30 * time.Second
	captureWorkers = 6
	// maxPathLen bounds the captured command depth: root, top-level
	// commands, and resource operations. Deeper operations are only reachable
	// through their parent resource entry.
	maxPathLen = 2
	// maxCommands caps the captured command count, prioritizing the command
	// groups documented in the root help before alphabetical resources.
	maxCommands = 120
	// skipCommands are Cobra generated help commands that are not captured.
	skipCommands = "help"
)

// Adapter implements spellbook.Adapter and spellbook.Refresher for stripe.
type Adapter struct{}

// New returns the stripe adapter.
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

// Index parses the committed fixtures and returns the stripe spellbook data.
// It never executes the stripe binary and never touches the network.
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
		return spellbook.Result{}, errors.New("stripe: fixtures contain no help entries")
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

// Refresh re-captures the stripe help fixtures from a local binary. The
// binary path comes from SPELL_STRIPE_BIN, falling back to the pinned path.
// The command set combines the root help groups with the command map, capped
// at maxCommands entries, and is captured with a small worker pool.
func (a *Adapter) Refresh(ctx context.Context, fixtureDir string, logf func(format string, args ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	bin, err := resolveBinary()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
		return fmt.Errorf("stripe: create fixture dir: %w", err)
	}

	logf("stripe: reading version from %s", bin)
	versionOut, err := runCapture(ctx, []string{bin, "--version"}, captureTimeout)
	if err != nil {
		return fmt.Errorf("stripe --version: %w", err)
	}
	version := stripeVersion(versionOut)
	if version == "" {
		return errors.New("stripe --version: could not parse version output")
	}

	logf("stripe: capturing root help")
	rootOut, err := runCapture(ctx, []string{bin, "--help"}, captureTimeout)
	if err != nil {
		return fmt.Errorf("stripe --help: %w", err)
	}
	rootText := sanitizeHelp(rootOut)
	if !strings.Contains(rootText, "Usage:") {
		return errors.New("stripe --help: output does not look like help text")
	}

	candidates, err := stripeCandidates(ctx, bin, rootText, logf)
	if err != nil {
		return err
	}
	logf("stripe: capturing %d commands", len(candidates))
	outputs, err := captureBatch(ctx, bin, candidates, logf)
	if err != nil {
		return err
	}
	help := map[string]string{"": rootText}
	for i, path := range candidates {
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
		SourceRef:      fmt.Sprintf("stripe --help, stripe <command> --help, and stripe --map=paths output, Stripe CLI %s", version),
		AdapterVersion: adapterVersion,
	}
	if err := writeFixtures(fixtureDir, meta, help); err != nil {
		return err
	}
	logf("stripe: wrote %d help documents (version %s)", len(help), version)
	return nil
}

// stripeCandidates builds the deterministic capture list. Priority order:
// the command groups documented in the root help, then the second-level
// operations of those commands from the command map, then the remaining
// top-level commands from the command map alphabetically, capped at
// maxCommands.
func stripeCandidates(ctx context.Context, bin, rootText string, logf func(format string, args ...any)) ([][]string, error) {
	captured := map[string]bool{"": true}
	var candidates [][]string
	for _, c := range parseDoc(rootText).Commands {
		if c.Name == skipCommands || captured[c.Name] {
			continue
		}
		captured[c.Name] = true
		candidates = append(candidates, []string{c.Name})
	}

	logf("stripe: reading command map")
	mapOut, err := runCapture(ctx, []string{bin, "--map=paths"}, captureTimeout)
	if err != nil {
		return nil, fmt.Errorf("stripe --map=paths: %w", err)
	}
	topLevel, pairs := parseCommandMap(mapOut)

	var pairPaths [][]string
	for _, p := range pairs {
		if captured[p[0]] {
			pairPaths = append(pairPaths, p)
		}
	}
	sortPaths(pairPaths)
	var remaining [][]string
	for _, t := range topLevel {
		if !captured[t] {
			remaining = append(remaining, []string{t})
		}
	}
	sortPaths(remaining)

	candidates = append(candidates, pairPaths...)
	candidates = append(candidates, remaining...)
	if len(candidates) > maxCommands {
		candidates = candidates[:maxCommands]
	}
	return candidates, nil
}

// parseCommandMap extracts command paths from `stripe --map=paths` output.
// Each line reads "stripe <command...>". It returns the unique top-level
// commands and the unique depth-two paths, both sorted.
func parseCommandMap(text string) ([]string, [][]string) {
	topSet := make(map[string]bool)
	pairSet := make(map[string]bool)
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != toolName {
			continue
		}
		tokens := fields[1:]
		valid := true
		for _, t := range tokens {
			if !cobrahelp.ValidCommandName(t) {
				valid = false
				break
			}
		}
		if !valid {
			continue
		}
		if len(tokens) > maxPathLen {
			tokens = tokens[:maxPathLen]
		}
		topSet[tokens[0]] = true
		if len(tokens) >= 2 {
			pairSet[tokens[0]+" "+tokens[1]] = true
		}
	}
	top := make([]string, 0, len(topSet))
	for t := range topSet {
		top = append(top, t)
	}
	sort.Strings(top)
	var pairs [][]string
	for p := range pairSet {
		pairs = append(pairs, strings.Fields(p))
	}
	sortPaths(pairs)
	return top, pairs
}

// sortPaths orders command paths by their joined key for deterministic
// capture order.
func sortPaths(paths [][]string) {
	sort.Slice(paths, func(i, j int) bool {
		return strings.Join(paths[i], " ") < strings.Join(paths[j], " ")
	})
}

// captureEnv returns the terminal neutral capture environment plus the home
// directory variables the Stripe CLI requires to start at all.
func captureEnv() []string {
	var home []string
	for _, key := range []string{"HOMEDRIVE", "HOMEPATH", "USERPROFILE", "TEMP", "TMP", "APPDATA", "LOCALAPPDATA"} {
		if v := os.Getenv(key); v != "" {
			home = append(home, key+"="+v)
		}
	}
	return helptext.DefaultEnv(home...)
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
	cmd.Env = captureEnv()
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

// resolveBinary returns the stripe executable to capture from.
func resolveBinary() (string, error) {
	if p := strings.TrimSpace(os.Getenv(envBinary)); p != "" {
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("%s=%s: %w", envBinary, p, err)
		}
		return p, nil
	}
	if _, err := os.Stat(pinnedBinary); err != nil {
		return "", fmt.Errorf("stripe binary not found: set %s or restore %s", envBinary, pinnedBinary)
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
			logf("stripe: skipping %s: %v", strings.Join(paths[i], " "), err)
		}
	}
	if skipped == len(paths) && len(paths) > 0 {
		return nil, fmt.Errorf("stripe: every help capture in the batch failed (first error: %v)", errs[0])
	}
	return outputs, nil
}

var stripeVersionRe = regexp.MustCompile(`(?m)^stripe version (\S+)`)

// stripeVersion extracts the version from "stripe version 1.57.0".
func stripeVersion(text string) string {
	if m := stripeVersionRe.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return helptext.VersionFromText(text)
}

// sanitizeHelp normalizes captured output with the shared helptext rules and
// removes the agent guidance block that stripe prints in help pages.
func sanitizeHelp(text string) string {
	return stripAgentGuidance(restoreSymbols(helptext.Sanitize(protectSymbols(text))))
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
		return meta, fmt.Errorf("stripe: read meta.json: %w", err)
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return meta, fmt.Errorf("stripe: parse meta.json: %w", err)
	}
	if meta.ID != ToolID {
		return meta, fmt.Errorf("stripe: fixture metadata id %q, want %q", meta.ID, ToolID)
	}
	if meta.Name == "" || meta.Summary == "" {
		return meta, errors.New("stripe: fixture metadata missing name or summary")
	}
	return meta, nil
}

// loadHelp reads the committed help.json, which maps command paths to help
// text. The empty key is the root command.
func loadHelp(fixtureDir string) (map[string]string, error) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "help.json"))
	if err != nil {
		return nil, fmt.Errorf("stripe: read help.json: %w", err)
	}
	var help map[string]string
	if err := json.Unmarshal(data, &help); err != nil {
		return nil, fmt.Errorf("stripe: parse help.json: %w", err)
	}
	if len(help) == 0 {
		return nil, errors.New("stripe: help.json is empty")
	}
	return help, nil
}

// writeFixtures atomically writes meta.json and help.json. JSON marshaling
// sorts map keys, so help.json is deterministic for a given capture.
func writeFixtures(fixtureDir string, meta metaFile, help map[string]string) error {
	if err := writeJSONAtomic(filepath.Join(fixtureDir, "meta.json"), meta); err != nil {
		return fmt.Errorf("stripe: write meta.json: %w", err)
	}
	if err := writeJSONAtomic(filepath.Join(fixtureDir, "help.json"), help); err != nil {
		return fmt.Errorf("stripe: write help.json: %w", err)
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
