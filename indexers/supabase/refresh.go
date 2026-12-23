package supabase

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
	captureTimeout     = 30
	maxCaptureDepth    = 4
	maxCaptureCommands = 300
)

// versionRe matches a dotted version number in binary output.
var versionRe = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?`)

// Refresh recaptures fixtures from a locally installed Supabase CLI binary.
// The binary path comes from SPELL_SUPABASE_BIN (an executable, or a .js
// entrypoint that runs under node), or falls back to "supabase" on PATH.
// Refresh writes meta.json and help.json atomically and is only invoked by
// spellgen --refresh; Index never touches the binary or the network.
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
		return fmt.Errorf("run supabase --version: %w", err)
	}
	version := versionRe.FindString(versionOut)
	if version == "" {
		return fmt.Errorf("no version number in supabase --version output %q", versionOut)
	}

	commands, err := captureHelpTree(ctx, argv0, logf)
	if err != nil {
		return err
	}
	logf("[supabase] captured %d commands for version %s", len(commands), version)

	if err := writeMeta(fixtureDir, version); err != nil {
		return err
	}
	return writeHelp(fixtureDir, commands)
}

// resolveBinary returns the argv prefix for invoking the Supabase CLI.
func resolveBinary() ([]string, error) {
	if bin := os.Getenv("SPELL_SUPABASE_BIN"); bin != "" {
		return argvForPath(bin)
	}
	path, err := exec.LookPath("supabase")
	if err != nil {
		return nil, fmt.Errorf("locate supabase binary: %w; set SPELL_SUPABASE_BIN to the binary or its .js entrypoint", err)
	}
	return argvForPath(path)
}

// argvForPath maps a binary path to an argv prefix. JavaScript entrypoints
// run under node; Windows shell shims are rejected because commands must run
// as direct argv without a shell.
func argvForPath(path string) ([]string, error) {
	switch {
	case strings.EqualFold(filepath.Ext(path), ".js"):
		return []string{"node", path}, nil
	case strings.EqualFold(filepath.Ext(path), ".cmd"), strings.EqualFold(filepath.Ext(path), ".bat"):
		return nil, fmt.Errorf("%s is a shell shim; set SPELL_SUPABASE_BIN to a real executable or .js entrypoint", path)
	}
	return []string{path}, nil
}

// captureEnv returns the current process environment plus the terminal
// neutral variables so captured help output is color and banner free.
func captureEnv() []string {
	return append(os.Environ(), helptext.DefaultEnv()...)
}

// runHelp runs "<binary> [path...] --help" and returns sanitized output.
func runHelp(ctx context.Context, argv0, path []string) (string, error) {
	args := make([]string, 0, len(argv0)+len(path)+1)
	args = append(args, argv0...)
	args = append(args, path...)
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

// discoverSubcommands extracts child command names from a parsed help text.
func discoverSubcommands(text string) []string {
	p := parseHelp(sanitizeHelp(text))
	names := make([]string, 0, len(p.subcommands))
	for _, sc := range p.subcommands {
		if sc.name == "help" || sc.name == "completion" {
			continue
		}
		names = append(names, sc.name)
	}
	return names
}

// captureHelpTree walks the command tree breadth first with bounded
// concurrency, capturing help text for every discovered command node.
func captureHelpTree(ctx context.Context, argv0 []string, logf func(string, ...any)) (map[string]string, error) {
	commands := map[string]string{}
	visited := map[string]bool{"": true}

	root, err := runHelp(ctx, argv0, nil)
	if err != nil {
		return nil, fmt.Errorf("capture root help: %w", err)
	}
	commands[""] = root

	level := [][]string{{}}
	for len(level) > 0 && len(commands) < maxCaptureCommands {
		type result struct {
			path []string
			text string
			err  error
		}
		results := make([]result, len(level))
		sem := make(chan struct{}, captureConcurrency)
		var wg sync.WaitGroup
		for i, path := range level {
			wg.Add(1)
			go func(i int, path []string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				text, err := runHelp(ctx, argv0, path)
				results[i] = result{path: path, text: text, err: err}
			}(i, path)
		}
		wg.Wait()

		next := [][]string{}
		enqueued := map[string]bool{}
		for _, r := range results {
			key := strings.Join(r.path, " ")
			if r.err != nil {
				logf("[supabase] help %q failed: %v", key, r.err)
				continue
			}
			commands[key] = r.text
			if len(r.path) >= maxCaptureDepth || len(commands) >= maxCaptureCommands {
				continue
			}
			for _, name := range discoverSubcommands(r.text) {
				child := make([]string, 0, len(r.path)+1)
				child = append(child, r.path...)
				child = append(child, name)
				childKey := strings.Join(child, " ")
				if visited[childKey] || enqueued[childKey] {
					continue
				}
				enqueued[childKey] = true
				next = append(next, child)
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
		Tool:       "supabase",
		Name:       "supabase",
		Version:    version,
		SourceKind: "help",
		SourceRef:  fmt.Sprintf("supabase@%s help output", version),
	}
	if old, err := loadMeta(fixtureDir); err == nil {
		meta.Aliases = old.Aliases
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
