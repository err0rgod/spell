package render

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"spell/internal/helptext"
	"spell/internal/spellbook"
)

// Refresh tuning. Help capture runs the binary concurrently under a hard
// timeout, and the tree walk is bounded so a chatty binary cannot produce an
// unbounded fixture set.
const (
	maxDepth    = 4                // longest captured command path, in tokens
	maxCommands = 400              // maximum captured help texts including the root
	helpTimeout = 20 * time.Second // per help invocation
	maxAttempts = 3                // attempts per help invocation
	poolSize    = 6                // concurrent help invocations
)

// childGroup holds the discovered children of one parent path.
type childGroup struct {
	parent   []string
	children []string
}

// Refresh recaptures the render help tree from a local binary and rewrites the
// fixture files atomically. Every invocation is a direct argv; no shell is
// involved and no binary content is stored in fixtures.
func (a *Adapter) Refresh(ctx context.Context, fixtureDir string, logf func(string, ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	argv, version, err := locateBinary(ctx)
	if err != nil {
		return err
	}
	logf("render: capturing help with %s (version %s)", strings.Join(argv, " "), version)

	rootText, err := fetchHelp(ctx, argv, nil)
	if err != nil {
		return fmt.Errorf("render: root help: %w", err)
	}
	captured := map[string]string{"": rootText}

	// Breadth-first walk. Each layer expands parents whose path length equals
	// the layer depth minus one.
	frontier := [][]string{nil}
	for depth := 1; depth <= maxDepth; depth++ {
		budget := maxCommands - len(captured)
		if budget <= 0 {
			break
		}
		var groups []childGroup
		for _, parent := range frontier {
			if len(parent) != depth-1 {
				continue
			}
			kids := childrenOf(captured[strings.Join(parent, " ")])
			if len(kids) > 0 {
				groups = append(groups, childGroup{parent: parent, children: kids})
			}
		}
		layer := selectRoundRobin(groups, budget)
		if len(layer) == 0 {
			continue
		}
		logf("render: depth %d: capturing %d paths", depth, len(layer))
		got := fetchBatch(ctx, argv, layer, logf)
		next := make([][]string, 0, len(got))
		for _, p := range layer {
			key := strings.Join(p, " ")
			if text, ok := got[key]; ok {
				captured[key] = text
				next = append(next, p)
			}
		}
		frontier = next
	}

	m := meta{
		ID:                toolID,
		Name:              toolName,
		Summary:           helptext.FirstSentence(parseHelp(rootText).Description),
		Version:           version,
		SourceKind:        "help",
		SourceRef:         "render --help captured from the local Render CLI v" + displayVersion(version),
		AdapterVersion:    spellbook.AdapterVersion,
		CommandCount:      len(captured),
		SubcommandAliases: collectAliases(captured),
	}
	if err := writeFixtures(fixtureDir, m, captured); err != nil {
		return err
	}
	logf("render: captured %d help texts", len(captured))
	return nil
}

// childrenOf parses the SUBCOMMANDS section of a captured help text and
// returns the child command names in source order.
func childrenOf(text string) []string {
	p := parseHelp(text)
	kids := make([]string, 0, len(p.Subcommands))
	for _, c := range p.Subcommands {
		kids = append(kids, c.Name)
	}
	return kids
}

// collectAliases records "(alias: x)" notes from every captured listing,
// keyed by child command path.
func collectAliases(texts map[string]string) map[string]string {
	paths := make([]string, 0, len(texts))
	for p := range texts {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	out := map[string]string{}
	for _, p := range paths {
		base := strings.Fields(p)
		for _, c := range parseHelp(texts[p]).Subcommands {
			if len(c.Aliases) == 0 {
				continue
			}
			child := strings.Join(append(base, c.Name), " ")
			out[child] = strings.Join(c.Aliases, ", ")
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// selectRoundRobin collects one child per group per pass and orders candidates
// by pass index, then parent path, so early passes cover every parent before
// later passes revisit them.
func selectRoundRobin(groups []childGroup, limit int) [][]string {
	if limit <= 0 || len(groups) == 0 {
		return nil
	}
	type cand struct {
		pass int
		key  string
		path []string
	}
	var cands []cand
	for pass := 0; ; pass++ {
		progress := false
		for _, g := range groups {
			if pass < len(g.children) {
				path := appendPath(g.parent, g.children[pass])
				cands = append(cands, cand{
					pass: pass,
					key:  strings.Join(path, " "),
					path: path,
				})
				progress = true
			}
		}
		if !progress {
			break
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].pass != cands[j].pass {
			return cands[i].pass < cands[j].pass
		}
		return cands[i].key < cands[j].key
	})
	if len(cands) > limit {
		cands = cands[:limit]
	}
	out := make([][]string, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.path)
	}
	return out
}

// fetchBatch captures help for every path with a bounded worker pool. Results
// are keyed by the space-joined path; failed paths are reported through logf
// and omitted so their subtrees are skipped.
func fetchBatch(ctx context.Context, argv []string, paths [][]string, logf func(string, ...any)) map[string]string {
	out := make(map[string]string, len(paths))
	if len(paths) == 0 {
		return out
	}
	sem := make(chan struct{}, poolSize)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, p := range paths {
		wg.Add(1)
		go func(path []string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			text, err := fetchHelp(ctx, argv, path)
			if err != nil {
				logf("render: skip %s: %v", strings.Join(path, " "), err)
				return
			}
			mu.Lock()
			out[strings.Join(path, " ")] = text
			mu.Unlock()
		}(copyPath(p))
	}
	wg.Wait()
	return out
}

// fetchHelp runs "<bin> <path...> --help" with retries and returns the
// sanitized help text. Non-zero exit codes still count as success when the
// process produced help output. The raw output is captured directly rather
// than through helptext.RunCommand because that helper pre-sanitizes, and the
// sanitizer strips characters StripAgentBlocks and flag placeholders need.
func fetchHelp(ctx context.Context, argv []string, path []string) (string, error) {
	args := make([]string, 0, len(argv)+len(path)+1)
	args = append(args, argv...)
	args = append(args, path...)
	args = append(args, "--help")
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 {
			delay := time.Duration(attempt-1) * 500 * time.Millisecond
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(delay):
			}
		}
		text, err := runCapture(ctx, args, helpTimeout)
		if err != nil {
			lastErr = err
			continue
		}
		if strings.TrimSpace(text) == "" {
			lastErr = errors.New("empty help output")
			continue
		}
		return sanitizeHelp(text), nil
	}
	if lastErr == nil {
		lastErr = errors.New("help capture failed")
	}
	return "", fmt.Errorf("after %d attempts: %w", maxAttempts, lastErr)
}

// runCapture executes argv directly with stdin closed and returns the combined
// stdout and stderr. It mirrors helptext.RunCommand's exit handling but keeps
// the output un-sanitized until sanitizeHelp has processed it.
func runCapture(ctx context.Context, argv []string, timeout time.Duration) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Env = captureEnv()
	cmd.Stdin = nil
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	err := cmd.Run()
	if runCtx.Err() != nil {
		return "", runCtx.Err()
	}
	combined := strings.TrimRight(out.String(), "\n") + "\n" + errOut.String()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			// Help commands may exit non-zero and still print useful text.
			return combined, nil
		}
		return "", err
	}
	return combined, nil
}

// symbolSentinels maps ASCII symbols that helptext.Sanitize would otherwise
// strip (they are Unicode symbol class characters) to private sentinel bytes.
// Captured help keeps placeholders such as <FORMAT>, paths like ~/.render,
// and code references intact this way.
var symbolSentinels = map[rune]byte{
	'<': 0x01,
	'>': 0x02,
	'=': 0x03,
	'|': 0x04,
	'$': 0x05,
	'+': 0x06,
	'^': 0x07,
	'~': 0x0B,
	'`': 0x0C,
}

// sentinelSymbols is the reverse of symbolSentinels.
var sentinelSymbols = func() map[rune]rune {
	m := make(map[rune]rune, len(symbolSentinels))
	for sym, sent := range symbolSentinels {
		m[rune(sent)] = sym
	}
	return m
}()

// protectSymbols swaps strippable symbols for sentinel bytes.
func protectSymbols(s string) string {
	return strings.Map(func(r rune) rune {
		if b, ok := symbolSentinels[r]; ok {
			return rune(b)
		}
		return r
	}, s)
}

// restoreSymbols swaps sentinel bytes back to their original symbols.
func restoreSymbols(s string) string {
	return strings.Map(func(r rune) rune {
		if sym, ok := sentinelSymbols[r]; ok {
			return sym
		}
		return r
	}, s)
}

// sanitizeHelp normalizes captured output. Escape sequences are stripped
// first, then agent blocks while their markers are still intact, then
// strippable symbols are shielded before the shared sanitizer runs.
func sanitizeHelp(s string) string {
	s = helptext.StripANSIRunes(s)
	s = collapseAgentBlockBlanks(s)
	s = helptext.StripAgentBlocks(s)
	s = protectSymbols(s)
	s = helptext.Sanitize(s)
	return restoreSymbols(s)
}

// agentBlockStarts are the line prefixes that begin agent-directed blocks.
// helptext.StripAgentBlocks ends a block at the first blank line, but agent
// blocks in render help contain internal blank lines; dropping those blanks
// first lets the shared stripper remove the whole block.
var agentBlockStarts = []string{
	"=== STOP: AGENT COMMAND DISCOVERY ===",
	"Automation notes:",
	"Start here (for AI agents):",
	"Tip: Using an AI coding agent?",
}

// collapseAgentBlockBlanks removes blank lines inside agent-directed blocks.
func collapseAgentBlockBlanks(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	inBlock := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inBlock {
			for _, m := range agentBlockStarts {
				if strings.HasPrefix(trimmed, m) {
					inBlock = true
					break
				}
			}
			out = append(out, line)
			continue
		}
		if trimmed == "" {
			continue
		}
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			// An unindented non-blank line ends the block.
			inBlock = false
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// captureEnv returns the process environment with terminal-neutral overrides
// appended; os/exec resolves duplicate keys to the last value, so the neutral
// settings win while the child keeps PATH and SystemRoot.
func captureEnv() []string {
	return append(os.Environ(), helptext.DefaultEnv()...)
}

// appendPath returns a new slice with child appended to parent.
func appendPath(parent []string, child string) []string {
	p := make([]string, 0, len(parent)+1)
	p = append(p, parent...)
	return append(p, child)
}

// copyPath returns a defensive copy of a command path slice.
func copyPath(path []string) []string {
	p := make([]string, len(path))
	copy(p, path)
	return p
}

// displayVersion renders an empty version as "unknown" for provenance text.
func displayVersion(v string) string {
	if v == "" {
		return "unknown"
	}
	return v
}

// writeFixtures writes meta.json and help.json into fixtureDir. Each file is
// written to a temporary file first and then renamed, so readers never see
// partial JSON.
func writeFixtures(dir string, m meta, texts map[string]string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("render: create fixture dir: %w", err)
	}
	if err := writeJSONAtomic(filepath.Join(dir, "help.json"), texts); err != nil {
		return fmt.Errorf("render: write help.json: %w", err)
	}
	if err := writeJSONAtomic(filepath.Join(dir, "meta.json"), m); err != nil {
		return fmt.Errorf("render: write meta.json: %w", err)
	}
	return nil
}

// writeJSONAtomic marshals v with two space indentation and stable key order
// (encoding/json sorts map keys) and replaces path atomically.
func writeJSONAtomic(path string, v any) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".spelltmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() {
		if err != nil {
			os.Remove(tmpPath)
		}
	}()
	enc := json.NewEncoder(tmp)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err = enc.Encode(v); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmpPath, path); err != nil {
		return err
	}
	return nil
}

// locateBinary finds a runnable render CLI and its version. Resolution order:
// RENDER_BIN override, PATH lookup, then the default per-user install layout
// under the local application data directory.
func locateBinary(ctx context.Context) (argv []string, version string, err error) {
	var candidates []string
	if p := strings.TrimSpace(os.Getenv("RENDER_BIN")); p != "" {
		candidates = append(candidates, p)
	}
	if p, e := exec.LookPath("render"); e == nil {
		candidates = append(candidates, p)
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		candidates = append(candidates,
			filepath.Join(local, "Programs", "render-cli", "render.exe"),
			filepath.Join(local, "Programs", "render-cli", "bin", "render.exe"),
		)
	}
	var lastErr error
	for _, c := range candidates {
		a, e := runnerFor(c)
		if e != nil {
			lastErr = e
			continue
		}
		if !verifyBinary(ctx, a) {
			lastErr = fmt.Errorf("%s did not answer --help", c)
			continue
		}
		v := versionFromRun(ctx, a)
		return a, v, nil
	}
	if lastErr == nil {
		lastErr = errors.New("no render installation found")
	}
	return nil, "", fmt.Errorf("render: %w", lastErr)
}

// runnerFor resolves one candidate path into executable argv. Windows batch
// shims are rejected because os/exec refuses to run them directly.
func runnerFor(path string) ([]string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, fmt.Errorf("%s is a directory", path)
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cmd", ".bat", ".ps1":
		return nil, fmt.Errorf("%s is a shim script; install the native render binary", path)
	}
	if head, ok := readFileHead(path, 512); ok {
		line := firstLine(head)
		if strings.HasPrefix(line, "#!") {
			if !strings.Contains(line, "node") {
				return nil, fmt.Errorf("%s uses an unsupported interpreter: %s",
					path, strings.TrimSpace(strings.TrimPrefix(line, "#!")))
			}
			node, e := exec.LookPath("node")
			if e != nil {
				return nil, fmt.Errorf("node is required to run this render script: %w", e)
			}
			return []string{node, path}, nil
		}
	}
	// A real executable.
	return []string{path}, nil
}

// readFileHead returns the first n bytes of a file.
func readFileHead(path string, n int) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, int64(n)))
	if err != nil && len(buf) == 0 {
		return "", false
	}
	return string(buf), true
}

// firstLine returns the first line of s without its newline.
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// verifyBinary checks that argv answers --help with non-empty output.
func verifyBinary(ctx context.Context, argv []string) bool {
	args := append(append([]string{}, argv...), "--help")
	text, _, err := helptext.RunCommand(ctx, args, captureEnv(), 15*time.Second)
	return err == nil && strings.TrimSpace(text) != ""
}

// versionFromRun asks the binary for its version, falling back to the title
// line of the root help text.
func versionFromRun(ctx context.Context, argv []string) string {
	args := append(append([]string{}, argv...), "--version")
	text, _, err := helptext.RunCommand(ctx, args, captureEnv(), 15*time.Second)
	if err == nil {
		if v := helptext.VersionFromText(text); v != "" {
			return v
		}
	}
	root, _, e := helptext.RunCommand(ctx, append(append([]string{}, argv...), "--help"), captureEnv(), 15*time.Second)
	if e != nil {
		return ""
	}
	if m := titleVersionRe.FindStringSubmatch(firstLine(root)); m != nil {
		return strings.TrimPrefix(m[1], "v")
	}
	return ""
}
