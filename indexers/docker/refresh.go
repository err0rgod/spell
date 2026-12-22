package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"spell/internal/helptext"
)

// Refresh limits. Each help command gets a generous timeout; nodes are
// captured with a small worker pool so a full tree recapture stays quick.
const (
	refreshTimeout = 20 * time.Second
	refreshWorkers = 6
	refreshMaxDeep = 8
)

// Refresh recaptures the docker help tree from a local binary and rewrites
// the fixture files. The binary is taken from SPELL_DOCKER_BIN when set,
// otherwise from PATH. No daemon is required because only help output is
// captured. Fixtures are written atomically.
func (a *Adapter) Refresh(ctx context.Context, fixtureDir string, logf func(string, ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	bin, err := resolveBinary(envBinary, toolName)
	if err != nil {
		return fmt.Errorf("resolve docker binary: %w", err)
	}
	version, err := captureVersion(ctx, bin)
	if err != nil {
		return fmt.Errorf("capture docker version: %w", err)
	}
	texts, err := captureTree(ctx, bin, logf)
	if err != nil {
		return fmt.Errorf("capture docker help tree: %w", err)
	}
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
		return fmt.Errorf("write docker fixtures: %w", err)
	}
	logf("docker: wrote %d help texts (version %s)", len(texts), version)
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

// captureVersion runs the version command and extracts the version number.
func captureVersion(ctx context.Context, bin string) (string, error) {
	raw, ok, err := runCapture(ctx, []string{bin, "--version"}, refreshEnv(), refreshTimeout)
	if err != nil || !ok {
		return "", err
	}
	version := strings.Trim(helptext.VersionFromText(sanitizeHelp(raw)), ",;")
	if version == "" {
		return "", fmt.Errorf("no version number found in %q output", bin+" --version")
	}
	return version, nil
}

// refreshEnv inherits the process environment and overrides the terminal
// related variables so captured help is color free and deterministic.
func refreshEnv() []string {
	return append(os.Environ(), helptext.DefaultEnv()...)
}

// captureNode runs "<bin> <path...> --help" and returns the sanitized text.
// The second result reports whether usable output was captured.
func captureNode(ctx context.Context, bin string, path []string) (string, bool) {
	argv := make([]string, 0, len(path)+2)
	argv = append(argv, bin)
	argv = append(argv, path...)
	argv = append(argv, "--help")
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

// usableHelp reports whether a captured text is a genuine help document for
// the command rather than an error fallback. Unknown docker commands print
// the root usage text, and subcommand names shadowed by a CLI plugin print
// the plugin help instead, so the usage line must mention the command.
func usableHelp(text, rootText, parentText string, path []string) bool {
	if strings.Contains(text, "is not a docker command") {
		return false
	}
	if text == rootText || text == parentText {
		return false
	}
	if len(path) > 0 {
		last := strings.ToLower(path[len(path)-1])
		if first := firstUsageLine(text); first != "" &&
			!strings.Contains(" "+strings.ToLower(first)+" ", " "+last+" ") {
			return false
		}
	}
	return strings.Contains(text, "Usage")
}

// firstUsageLine returns the first usage line of a captured help text, either
// the text after the "Usage:" heading or the first indented line below it.
func firstUsageLine(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "Usage") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "Usage"))
		rest = strings.TrimSpace(strings.TrimPrefix(rest, ":"))
		if rest != "" {
			return rest
		}
		if i+1 < len(lines) {
			return strings.TrimSpace(lines[i+1])
		}
	}
	return ""
}

// node is one queued command during the tree walk.
type node struct {
	path       []string
	parentText string // captured help of the parent, used for fallback checks
}

// captureTree walks the command tree breadth first, capturing every listed
// command help text, including plugin trees such as compose and buildx.
// Discovery uses the same parser as Index so fixtures and entries agree.
func captureTree(ctx context.Context, bin string, logf func(string, ...any)) (map[string]string, error) {
	rootText, ok := captureNode(ctx, bin, nil)
	if !ok {
		return nil, fmt.Errorf("no output from docker --help")
	}
	texts := map[string]string{"": rootText}
	level := childNodes(nil, rootText, parseHelp(rootText))
	seen := map[string]bool{"": true}
	for _, nd := range level {
		seen[pathKey(nd.path)] = true
	}
	for depth := 0; len(level) > 0 && depth < refreshMaxDeep; depth++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		paths := make([][]string, len(level))
		for i, nd := range level {
			paths[i] = nd.path
		}
		results := captureLevel(ctx, bin, paths)
		var next []node
		for i, nd := range level {
			result := results[i]
			if !result.ok {
				logf("docker: skip %s: no help output", pathKey(nd.path))
				continue
			}
			if !usableHelp(result.text, rootText, nd.parentText, nd.path) {
				logf("docker: skip %s: output is an error fallback", pathKey(nd.path))
				continue
			}
			texts[pathKey(nd.path)] = result.text
			for _, child := range childNodes(nd.path, result.text, parseHelp(result.text)) {
				key := pathKey(child.path)
				if seen[key] {
					continue
				}
				seen[key] = true
				next = append(next, child)
			}
		}
		sortNodes(next)
		level = next
	}
	return texts, nil
}

// childNodes builds the sorted child queue items of a parsed document.
func childNodes(parent []string, parentText string, d doc) []node {
	out := make([]node, 0, len(d.children))
	for _, c := range d.children {
		out = append(out, node{path: appendPath(parent, c.name), parentText: parentText})
	}
	sortNodes(out)
	return out
}

// appendPath returns a new path slice with name appended.
func appendPath(path []string, name string) []string {
	out := make([]string, 0, len(path)+1)
	out = append(out, path...)
	return append(out, name)
}

// pathKey joins a command path into the fixture key form.
func pathKey(path []string) string {
	return strings.Join(path, " ")
}

// sortNodes orders queue items lexicographically for deterministic capture.
func sortNodes(nodes []node) {
	sort.Slice(nodes, func(i, j int) bool {
		return pathKey(nodes[i].path) < pathKey(nodes[j].path)
	})
}

// captureResult holds one captured help text. ok reports whether usable
// output was captured.
type captureResult struct {
	text string
	ok   bool
}

// captureLevel captures every path in a level using the refresh worker pool.
// Results align with the input order; failed captures are reported as false.
func captureLevel(ctx context.Context, bin string, paths [][]string) []captureResult {
	results := make([]captureResult, len(paths))
	workers := refreshWorkers
	if len(paths) < workers {
		workers = len(paths)
	}
	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				text, ok := captureNode(ctx, bin, paths[i])
				results[i] = captureResult{text: text, ok: ok}
			}
		}()
	}
	for i := range paths {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return results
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
