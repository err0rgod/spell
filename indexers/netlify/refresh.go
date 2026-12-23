package netlify

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"spell/internal/helptext"
)

// Capture limits for Refresh. They mirror the committed fixture coverage.
const (
	captureConcurrency = 4
	captureTimeout     = 20
	maxCaptureDepth    = 3
	maxCaptureCommands = 150
)

// versionRe matches a dotted version number in binary output.
var versionRe = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?`)

// Refresh recaptures fixtures from a locally installed Netlify CLI. The
// entrypoint comes from SPELL_NETLIFY_BIN (a .js file run under node) or
// falls back to "netlify" on PATH. Refresh writes meta.json and help.json
// atomically and is only invoked by spellgen --refresh; Index never touches
// the binary or the network.
func (a *Adapter) Refresh(ctx context.Context, fixtureDir string, logf func(format string, args ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	argv0, err := resolveBinary()
	if err != nil {
		return err
	}
	versionOut, _, err := helptext.RunCommand(ctx, append(argv0[:len(argv0):len(argv0)], "--version"), captureEnv(), captureTimeout)
	if err != nil {
		return fmt.Errorf("run netlify --version: %w", err)
	}
	version := versionRe.FindString(versionOut)
	if version == "" {
		return fmt.Errorf("no version number in netlify --version output %q", versionOut)
	}

	commands, err := captureHelpTree(ctx, argv0, logf)
	if err != nil {
		return err
	}
	logf("[netlify] captured %d commands for version %s", len(commands), version)

	if err := writeMeta(fixtureDir, version); err != nil {
		return err
	}
	return writeHelp(fixtureDir, commands)
}

// resolveBinary returns the argv prefix for invoking the Netlify CLI. The CLI
// ships as a JavaScript entrypoint that runs under node.
func resolveBinary() ([]string, error) {
	if bin := os.Getenv("SPELL_NETLIFY_BIN"); bin != "" {
		return argvForPath(bin)
	}
	path, err := exec.LookPath("netlify")
	if err != nil {
		return nil, fmt.Errorf("locate netlify entrypoint: %w; set SPELL_NETLIFY_BIN to netlify-cli's run.js", err)
	}
	return argvForPath(path)
}

// argvForPath maps an entrypoint path to an argv prefix. JavaScript files run
// under node; Windows shell shims are rejected because commands must run as
// direct argv without a shell.
func argvForPath(path string) ([]string, error) {
	switch ext := filepath.Ext(path); {
	case strings.EqualFold(ext, ".js"), strings.EqualFold(ext, ".mjs"), strings.EqualFold(ext, ".cjs"):
		return []string{"node", path}, nil
	case strings.EqualFold(ext, ".cmd"), strings.EqualFold(ext, ".bat"):
		return nil, fmt.Errorf("%s is a shell shim; set SPELL_NETLIFY_BIN to a real executable or .js entrypoint", path)
	}
	return []string{path}, nil
}

// captureEnv returns the current process environment plus the terminal
// neutral variables so captured help output is color and banner free.
func captureEnv() []string {
	return append(os.Environ(), helptext.DefaultEnv()...)
}

// runHelp runs the CLI help command for one command node. Colon-style
// commands must be invoked with the colon-joined name as a single argv token.
func runHelp(ctx context.Context, argv0 []string, path []string, colon bool) (string, error) {
	prefix := append([]string{}, path...)
	if colon && len(path) > 0 {
		prefix = []string{strings.Join(path, ":")}
	}
	args := make([]string, 0, len(argv0)+len(prefix)+1)
	args = append(args, argv0...)
	args = append(args, prefix...)
	args = append(args, "--help")
	text, code, err := helptext.RunCommand(ctx, args, captureEnv(), captureTimeout)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("empty help output (exit %d)", code)
	}
	return text, nil
}

// usageMatchesPath reports whether the USAGE section of a captured help text
// names the captured command path. Some usage lines drop leading topic
// prefixes, so a suffix match is accepted.
func usageMatchesPath(text string, path []string) bool {
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "$") {
			continue
		}
		rest := strings.TrimPrefix(trimmed, "$")
		rest = strings.TrimSpace(rest)
		var cmd []string
		for _, tok := range strings.FieldsFunc(rest, func(r rune) bool { return r == ' ' || r == ':' }) {
			if len(cmd) == 0 && tok == "netlify" {
				// Drop the leading binary name when present.
				continue
			}
			if strings.ContainsAny(tok, "[]<>") {
				break
			}
			cmd = append(cmd, tok)
		}
		if len(cmd) == 0 {
			return len(path) == 0
		}
		if len(cmd) > len(path) {
			return false
		}
		offset := len(path) - len(cmd)
		for i, tok := range cmd {
			if tok != path[offset+i] {
				return false
			}
		}
		return true
	}
	// No USAGE line: only trust the root.
	return len(path) == 0
}

// discoverSubcommands extracts child command names from a parsed help text.
// The returned entries carry the listing style so colon commands can be
// invoked correctly.
func discoverSubcommands(text string) []listingEntry {
	p := parseHelp(sanitizeHelp(text))
	entries := make([]listingEntry, 0, len(p.subcommands))
	for _, sc := range p.subcommands {
		if sc.name == "" || sc.name == "help" {
			continue
		}
		entries = append(entries, sc)
	}
	return entries
}

// captureHelpTree walks the command tree breadth first with bounded
// concurrency, capturing help text for every discovered command node. A
// captured node is kept only when its USAGE section names its own path, which
// filters sibling echoes printed by leaf commands.
func captureHelpTree(ctx context.Context, argv0 []string, logf func(string, ...any)) (map[string]string, error) {
	commands := map[string]string{}
	visited := map[string]bool{"": true}

	root, err := runHelp(ctx, argv0, nil, false)
	if err != nil {
		return nil, fmt.Errorf("capture root help: %w", err)
	}
	commands[""] = root

	type queued struct {
		path  []string
		colon bool
	}
	level := []queued{{}}
	for len(level) > 0 && len(commands) < maxCaptureCommands {
		type result struct {
			node queued
			text string
			err  error
		}
		results := make([]result, len(level))
		sem := make(chan struct{}, captureConcurrency)
		var wg sync.WaitGroup
		for i, node := range level {
			wg.Add(1)
			go func(i int, node queued) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				text, err := runHelp(ctx, argv0, node.path, node.colon)
				results[i] = result{node: node, text: text, err: err}
			}(i, node)
		}
		wg.Wait()

		next := []queued{}
		enqueued := map[string]bool{}
		for _, r := range results {
			key := strings.Join(r.node.path, " ")
			if r.err != nil {
				logf("[netlify] help %q failed: %v", key, r.err)
				continue
			}
			if !usageMatchesPath(r.text, r.node.path) {
				logf("[netlify] skip %q: usage names a different command", key)
				continue
			}
			commands[key] = r.text
			if len(r.node.path) >= maxCaptureDepth || len(commands) >= maxCaptureCommands {
				continue
			}
			for _, sc := range discoverSubcommands(r.text) {
				tokens := strings.FieldsFunc(sc.name, func(r rune) bool { return r == ' ' || r == ':' })
				// Listings repeat the full parent path prefix; accept only
				// names that extend it, since leaf commands echo their
				// siblings instead.
				if len(tokens) <= len(r.node.path) {
					continue
				}
				match := true
				for i, tok := range r.node.path {
					if tokens[i] != tok {
						match = false
						break
					}
				}
				if !match {
					continue
				}
				child := append([]string{}, tokens[len(r.node.path):]...)
				childKey := strings.Join(child, " ")
				if visited[childKey] || enqueued[childKey] {
					continue
				}
				enqueued[childKey] = true
				next = append(next, queued{path: child, colon: strings.Contains(sc.name, ":")})
			}
		}
		for key := range enqueued {
			visited[key] = true
		}
		level = next
	}
	return commands, nil
}

// writeMeta writes meta.json atomically, preserving committed aliases and the
// source reference when the version is unchanged.
func writeMeta(fixtureDir, version string) error {
	meta := fixtureMeta{
		Tool:       "netlify",
		Name:       "netlify",
		Aliases:    []string{"ntl"},
		Version:    version,
		SourceKind: "help",
		SourceRef:  fmt.Sprintf("netlify-cli@%s help output", version),
	}
	if old, err := loadMeta(fixtureDir); err == nil {
		if len(old.Aliases) > 0 {
			meta.Aliases = old.Aliases
		}
		if old.SourceRef != "" && old.Version == version {
			meta.SourceRef = old.SourceRef
		}
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomic(filepath.Join(fixtureDir, "meta.json"), data)
}

// writeHelp writes help.json atomically. Keys are sorted by encoding/json and
// extraction artifacts are dropped defensively.
func writeHelp(fixtureDir string, commands map[string]string) error {
	help := make(map[string]string, len(commands))
	for key, text := range commands {
		if key != "" && isArtifactPath(key) {
			continue
		}
		help[key] = sanitizeHelp(text)
	}
	data, err := json.MarshalIndent(help, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomic(filepath.Join(fixtureDir, "help.json"), data)
}

// writeFileAtomic writes data to path through a temp file and rename so a
// crash never leaves a partial fixture behind.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("close %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("install %s: %w", path, err)
	}
	return nil
}
