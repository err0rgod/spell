package cloudflare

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
	maxCommands = 800              // maximum captured help texts including the root
	helpTimeout = 20 * time.Second // per help invocation
	maxAttempts = 3                // attempts per help invocation
	poolSize    = 6                // concurrent help invocations
	deepReserve = 80               // slots reserved at depth two for deeper layers
)

// seedPaths are representative deep commands captured before breadth-first
// discovery. The cf command tree has far more paths than the command cap, and
// these seeds guarantee that a complete nested read path, a destructive nested
// path, and their parent chains survive in the fixtures.
var seedPaths = [][]string{
	{"dns", "records"},
	{"dns", "records", "list"},
	{"dns", "records", "create"},
	{"workers", "delete"},
}

// childGroup holds the discovered children of one parent path.
type childGroup struct {
	parent   []string
	children []string
}

// Refresh recaptures the cf help tree from a local binary and rewrites the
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
	logf("cloudflare: capturing help with %s (version %s)", strings.Join(argv, " "), version)

	rootText, err := fetchHelp(ctx, argv, nil)
	if err != nil {
		return fmt.Errorf("cloudflare: root help: %w", err)
	}
	captured := map[string]string{"": rootText}

	// Seeds first so representative nested paths survive the command cap.
	for _, seed := range seedPaths {
		if len(seed) > maxDepth {
			continue
		}
		key := strings.Join(seed, " ")
		if _, ok := captured[key]; ok {
			continue
		}
		text, err := fetchHelp(ctx, argv, seed)
		if err != nil {
			logf("cloudflare: seed %s skipped: %v", key, err)
			continue
		}
		captured[key] = text
	}

	// Breadth-first walk. Each layer expands parents whose path length equals
	// the layer depth minus one, so seeded paths expand at their own depth.
	frontier := append([][]string{nil}, seedPaths...)
	for depth := 1; depth <= maxDepth; depth++ {
		budget := maxCommands - len(captured)
		if budget <= 0 {
			break
		}
		limit := budget
		if depth == 2 && budget > deepReserve {
			// Depth two has an order of magnitude more paths than the
			// remaining budget; keep slots for deeper layers.
			limit = budget - deepReserve
		}
		var groups []childGroup
		for _, parent := range frontier {
			if len(parent) != depth-1 {
				continue
			}
			kids := childrenOf(captured[strings.Join(parent, " ")], parent)
			if len(kids) > 0 {
				groups = append(groups, childGroup{parent: parent, children: kids})
			}
		}
		layer := selectRoundRobin(groups, limit)
		if len(layer) == 0 {
			continue
		}
		logf("cloudflare: depth %d: capturing %d paths", depth, len(layer))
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
		ID:             toolID,
		Name:           toolName,
		Aliases:        toolAliases,
		Summary:        helptext.FirstSentence(parseHelp(rootText, nil).Description),
		Version:        version,
		SourceKind:     "help",
		SourceRef:      "cf --help captured from the local cf " + displayVersion(version) + " install",
		AdapterVersion: spellbook.AdapterVersion,
		CommandCount:   len(captured),
	}
	if err := writeFixtures(fixtureDir, m, captured); err != nil {
		return err
	}
	logf("cloudflare: captured %d help texts", len(captured))
	return nil
}

// childrenOf parses the Commands section of a captured help text and returns
// the child command names in source order.
func childrenOf(text string, parent []string) []string {
	p := parseHelp(text, parent)
	kids := make([]string, 0, len(p.Commands))
	for _, c := range p.Commands {
		kids = append(kids, c.Child)
	}
	return kids
}

// selectRoundRobin collects one child per group per pass and orders candidates
// by pass index, then parent path, so early passes cover every parent before
// later passes revisit them. This spreads the capture budget evenly across
// product areas instead of spending it on the alphabetically first subtrees.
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
				cands = append(cands, cand{
					pass: pass,
					key:  strings.Join(appendPath(g.parent, g.children[pass]), " "),
					path: appendPath(g.parent, g.children[pass]),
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
				logf("cloudflare: skip %s: %v", strings.Join(path, " "), err)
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
// sanitizer rewrites the "===" banner markers StripAgentBlocks must match.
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
// the output un-sanitized so banner markers survive until StripAgentBlocks has
// removed them.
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
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			// Help commands may exit non-zero and still print useful text.
			return strings.TrimRight(out.String(), "\n") + "\n" + errOut.String(), nil
		}
		return "", err
	}
	return strings.TrimRight(out.String(), "\n") + "\n" + errOut.String(), nil
}

// symbolSentinels maps ASCII symbols that helptext.Sanitize would otherwise
// strip (they are Unicode symbol class characters) to private sentinel bytes.
// Captured help keeps placeholders such as <project-name>, flag=value notes,
// and code references like ~/.zshrc intact this way.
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
// first, then agent blocks while their markers are still intact (blank lines
// inside the blocks are dropped so they cannot terminate the removal early),
// then strippable symbols are shielded before the shared sanitizer runs.
func sanitizeHelp(s string) string {
	s = helptext.StripANSIRunes(s)
	s = collapseAgentBlockBlanks(s)
	s = helptext.StripAgentBlocks(s)
	s = protectSymbols(s)
	s = helptext.Sanitize(s)
	return restoreSymbols(s)
}

// agentBlockStarts are the line prefixes that begin agent-directed blocks.
// helptext.StripAgentBlocks ends a block at the first blank line; dropping
// blank lines inside a block first lets the shared stripper remove it whole.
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
		return fmt.Errorf("cloudflare: create fixture dir: %w", err)
	}
	if err := writeJSONAtomic(filepath.Join(dir, "help.json"), texts); err != nil {
		return fmt.Errorf("cloudflare: write help.json: %w", err)
	}
	if err := writeJSONAtomic(filepath.Join(dir, "meta.json"), m); err != nil {
		return fmt.Errorf("cloudflare: write meta.json: %w", err)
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

// locateBinary finds a runnable cf CLI and its version. Resolution order:
// CF_BIN or CLOUDFLARE_BIN override, PATH lookup, then the default npm global
// package layout. The npm distribution is a Node script, so the returned argv
// runs it with node directly; this avoids brittle .cmd shim execution.
func locateBinary(ctx context.Context) (argv []string, version string, err error) {
	var candidates []string
	for _, key := range []string{"CF_BIN", "CLOUDFLARE_BIN"} {
		if p := strings.TrimSpace(os.Getenv(key)); p != "" {
			candidates = append(candidates, p)
		}
	}
	for _, name := range []string{"cf", "cloudflare"} {
		if p, e := exec.LookPath(name); e == nil {
			candidates = append(candidates, p)
		}
	}
	if cfg, e := os.UserConfigDir(); e == nil {
		pkg := filepath.Join(cfg, "npm", "node_modules", "cf")
		candidates = append(candidates,
			filepath.Join(pkg, "bin", "cf"),
			filepath.Join(pkg, "bin", "cloudflare"),
			pkg,
		)
	}
	var lastErr error
	for _, c := range candidates {
		a, v, e := runnerFor(c)
		if e != nil {
			lastErr = e
			continue
		}
		if !verifyBinary(ctx, a) {
			lastErr = fmt.Errorf("%s did not answer --help", c)
			continue
		}
		if v == "" {
			v = versionFromRun(ctx, a)
		}
		return a, v, nil
	}
	if lastErr == nil {
		lastErr = errors.New("no cf installation found")
	}
	return nil, "", fmt.Errorf("cloudflare: %w", lastErr)
}

// runnerFor resolves one candidate path into executable argv plus the package
// version when it can be read without running the binary.
func runnerFor(path string) ([]string, string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, "", err
	}
	if st.IsDir() {
		return runnerForPackageRoot(path)
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cmd", ".bat", ".ps1":
		// npm shim script: the package lives in the sibling node_modules dir.
		return runnerForPackageRoot(filepath.Join(filepath.Dir(path), "node_modules"))
	}
	if head, ok := readFileHead(path, 512); ok {
		line := firstLine(head)
		if strings.HasPrefix(line, "#!") {
			if !strings.Contains(line, "node") {
				return nil, "", fmt.Errorf("%s uses an unsupported interpreter: %s",
					path, strings.TrimSpace(strings.TrimPrefix(line, "#!")))
			}
			return runnerForNodeScript(path)
		}
	}
	// A real executable, for example a compiled binary.
	return []string{path}, "", nil
}

// runnerForNodeScript builds node argv for a script and reads the version from
// the enclosing npm package when one is present.
func runnerForNodeScript(script string) ([]string, string, error) {
	argv, err := nodeArgv()
	if err != nil {
		return nil, "", err
	}
	version := ""
	for _, dir := range []string{filepath.Dir(script), filepath.Dir(filepath.Dir(script))} {
		if pj, e := readPackageJSON(filepath.Join(dir, "package.json")); e == nil && pj.Version != "" {
			version = pj.Version
			break
		}
	}
	return append(argv, script), version, nil
}

// runnerForPackageRoot resolves an npm package directory, or a node_modules
// root containing it, into node argv for the cf bin script.
func runnerForPackageRoot(root string) ([]string, string, error) {
	dirs := []string{root, filepath.Join(root, "cf"), filepath.Join(root, "cloudflare")}
	for _, dir := range dirs {
		pj, err := readPackageJSON(filepath.Join(dir, "package.json"))
		if err != nil {
			continue
		}
		script := packageBinScript(pj, dir)
		if script == "" {
			continue
		}
		if _, err := os.Stat(script); err != nil {
			continue
		}
		argv, err := nodeArgv()
		if err != nil {
			return nil, "", err
		}
		return append(argv, script), pj.Version, nil
	}
	return nil, "", fmt.Errorf("no cf package bin script found under %s", root)
}

// packageBinScript resolves the package.json bin entry for cf or cloudflare.
func packageBinScript(pj packageJSON, dir string) string {
	entries := map[string]string{}
	if len(pj.BinMap) > 0 {
		entries = pj.BinMap
	} else if pj.BinSingle != "" {
		entries["cf"] = pj.BinSingle
	}
	for _, name := range []string{"cf", "cloudflare"} {
		if rel, ok := entries[name]; ok && rel != "" {
			return filepath.Join(dir, filepath.FromSlash(rel))
		}
	}
	// Fall back to the conventional bin layout.
	for _, name := range []string{"cf", "cloudflare"} {
		p := filepath.Join(dir, "bin", name)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// packageJSON is the subset of npm package.json the adapter needs. The bin
// field is kept raw because npm allows either a string or an object.
type packageJSON struct {
	Name      string            `json:"name"`
	Version   string            `json:"version"`
	Bin       json.RawMessage   `json:"bin"`
	BinSingle string            `json:"-"`
	BinMap    map[string]string `json:"-"`
}

// readPackageJSON parses package.json and resolves the bin shorthand forms.
func readPackageJSON(path string) (packageJSON, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return packageJSON{}, err
	}
	var pj packageJSON
	if err := json.Unmarshal(raw, &pj); err != nil {
		return packageJSON{}, err
	}
	if len(pj.Bin) > 0 {
		var single string
		if json.Unmarshal(pj.Bin, &single) == nil {
			pj.BinSingle = single
		} else {
			var m map[string]string
			if json.Unmarshal(pj.Bin, &m) == nil {
				pj.BinMap = m
			}
		}
	}
	return pj, nil
}

// nodeArgv returns the argv prefix that runs Node scripts.
func nodeArgv() ([]string, error) {
	node, err := exec.LookPath("node")
	if err != nil {
		return nil, fmt.Errorf("node is required to run the cf package: %w", err)
	}
	return []string{node}, nil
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

// versionFromRun asks the binary for its version string.
func versionFromRun(ctx context.Context, argv []string) string {
	args := append(append([]string{}, argv...), "--version")
	text, _, err := helptext.RunCommand(ctx, args, captureEnv(), 15*time.Second)
	if err != nil {
		return ""
	}
	return helptext.VersionFromText(text)
}
