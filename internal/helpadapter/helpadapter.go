// Package helpadapter holds the shared fixture and text helpers used by
// command-line help adapters. It keeps per-tool adapter packages small while
// preserving deterministic, offline parsing.
package helpadapter

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"spell/internal/helptext"
	"spell/internal/spellbook"
)

// Meta mirrors fixtures/meta.json for a captured help fixture set.
type Meta struct {
	Tool       string   `json:"tool"`
	Name       string   `json:"name"`
	Aliases    []string `json:"aliases"`
	Version    string   `json:"version"`
	SourceKind string   `json:"source_kind"`
	SourceRef  string   `json:"source_ref"`
}

// LoadMeta reads and validates fixtures/meta.json for wantTool.
func LoadMeta(fixtureDir, wantTool string) (Meta, error) {
	var meta Meta
	data, err := os.ReadFile(filepath.Join(fixtureDir, "meta.json"))
	if err != nil {
		return meta, fmt.Errorf("read meta.json: %w", err)
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return meta, fmt.Errorf("parse meta.json: %w", err)
	}
	if meta.Tool != wantTool {
		return meta, fmt.Errorf("meta.json tool is %q, want %q", meta.Tool, wantTool)
	}
	if meta.Version == "" {
		return meta, fmt.Errorf("meta.json has empty version")
	}
	return meta, nil
}

// LoadHelp reads fixtures/help.json as a map from space-joined command paths
// to captured help text. The root command uses the empty string key.
func LoadHelp(fixtureDir string) (map[string]string, error) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "help.json"))
	if err != nil {
		return nil, fmt.Errorf("read help.json: %w", err)
	}
	var help map[string]string
	if err := json.Unmarshal(data, &help); err != nil {
		return nil, fmt.Errorf("parse help.json: %w", err)
	}
	if len(help) == 0 {
		return nil, fmt.Errorf("help.json contains no commands")
	}
	if _, ok := help[""]; !ok {
		return nil, fmt.Errorf("help.json is missing the root command entry")
	}
	return help, nil
}

// IsArtifactPath reports whether a captured path is an extraction artifact:
// heading echoes end with ':' and misparsed description lines produce
// capitalized tokens. Real CLI commands are lowercase kebab or colon names.
func IsArtifactPath(key string) bool {
	if strings.HasSuffix(key, ":") {
		return true
	}
	for _, tok := range strings.Fields(key) {
		for _, r := range tok {
			if r >= 'A' && r <= 'Z' {
				return true
			}
			break
		}
	}
	return false
}

// escapedSymbols maps ASCII symbol runes that helptext.Sanitize strips to
// private-use placeholders that survive sanitization.
var escapedSymbols = map[string]string{
	"<": "\uE100",
	">": "\uE101",
	"=": "\uE102",
	"|": "\uE103",
	"$": "\uE104",
	"+": "\uE105",
	"^": "\uE106",
	"`": "\uE107",
	"~": "\uE108",
}

func escapeSymbols(s string) string {
	for from, to := range escapedSymbols {
		s = strings.ReplaceAll(s, from, to)
	}
	return s
}

func unescapeSymbols(s string) string {
	for _, to := range escapedSymbols {
		from := symbolForPlaceholder(to)
		s = strings.ReplaceAll(s, to, from)
	}
	return s
}

func symbolForPlaceholder(placeholder string) string {
	for from, to := range escapedSymbols {
		if to == placeholder {
			return from
		}
	}
	return placeholder
}

// SanitizeHelp normalizes captured help text while preserving the ASCII
// symbols that CLI help syntax depends on.
func SanitizeHelp(text string) string {
	return unescapeSymbols(helptext.Sanitize(helptext.StripAgentBlocks(escapeSymbols(text))))
}

// TruncateText limits s to max runes, appending an ellipsis when cut.
func TruncateText(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return strings.TrimSpace(string(runes[:max])) + "..."
}

// HumanizePath builds a readable fallback summary from the command path.
func HumanizePath(path []string, root string) string {
	if len(path) == 0 {
		return root
	}
	last := path[len(path)-1]
	words := strings.Split(last, "-")
	for i, w := range words {
		if w == "" {
			continue
		}
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// IntentFor returns intent keywords for a command path: path words plus
// synonyms from the supplied verb and noun families.
func IntentFor(path []string, groups [][]string) string {
	var words []string
	seen := make(map[string]bool)
	add := func(w string) {
		w = strings.ToLower(strings.TrimSpace(w))
		if w == "" || seen[w] {
			return
		}
		seen[w] = true
		words = append(words, w)
	}
	var base []string
	for _, tok := range path {
		for _, w := range strings.Split(strings.ToLower(tok), "-") {
			add(w)
			base = append(base, w)
		}
	}
	for _, w := range base {
		for _, group := range groups {
			match := false
			for _, g := range group {
				if w == g {
					match = true
					break
				}
			}
			if match {
				for _, g := range group {
					add(g)
				}
			}
		}
	}
	return strings.Join(words, " ")
}

// RiskHintsFor returns deterministic risk hints for a command path.
func RiskHintsFor(path []string, destructiveVerbs map[string]bool) []string {
	for _, tok := range path {
		for _, w := range strings.Split(strings.ToLower(tok), "-") {
			if destructiveVerbs[w] {
				return []string{"destructive"}
			}
		}
	}
	return nil
}

// CaptureEnv returns the current process environment plus the terminal
// neutral variables so captured help is color and banner free.
func CaptureEnv() []string {
	return append(os.Environ(), helptext.DefaultEnv()...)
}

// WriteMeta writes meta.json atomically, preserving committed aliases and the
// source reference when the version is unchanged.
func WriteMeta(fixtureDir string, meta Meta) error {
	if old, err := LoadMeta(fixtureDir, meta.Tool); err == nil {
		meta.Aliases = old.Aliases
		if old.SourceRef != "" && old.Version == meta.Version {
			meta.SourceRef = old.SourceRef
		}
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return WriteFileAtomic(filepath.Join(fixtureDir, "meta.json"), data)
}

// WriteHelp writes help.json atomically with sorted keys and artifact paths
// dropped defensively.
func WriteHelp(fixtureDir string, commands map[string]string) error {
	help := make(map[string]string, len(commands))
	for key, text := range commands {
		if key != "" && IsArtifactPath(key) {
			continue
		}
		help[key] = SanitizeHelp(text)
	}
	data, err := json.MarshalIndent(help, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return WriteFileAtomic(filepath.Join(fixtureDir, "help.json"), data)
}

// WriteFileAtomic writes data to path through a temp file and rename so a
// crash never leaves a partial fixture behind.
func WriteFileAtomic(path string, data []byte) error {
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

// FixtureMeta mirrors fixtures/meta.json for adapters that store tool metadata
// as a separate document. Missing fields fall back to adapter defaults.
type FixtureMeta struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Aliases        []string `json:"aliases,omitempty"`
	Summary        string   `json:"summary,omitempty"`
	Version        string   `json:"version,omitempty"`
	SourceKind     string   `json:"source_kind,omitempty"`
	SourceRef      string   `json:"source_ref,omitempty"`
	AdapterVersion string   `json:"adapter_version,omitempty"`
}

// ToolInfo converts fixture metadata into spellbook tool metadata.
func (m FixtureMeta) ToolInfo() spellbook.ToolInfo {
	return spellbook.ToolInfo{
		ID:             m.ID,
		Name:           m.Name,
		Aliases:        m.Aliases,
		Summary:        m.Summary,
		Version:        m.Version,
		SourceKind:     m.SourceKind,
		SourceRef:      m.SourceRef,
		AdapterVersion: m.AdapterVersion,
	}
}

// LoadFixtures reads meta.json and help.json from fixtureDir and fills empty
// metadata fields from the adapter defaults.
func LoadFixtures(fixtureDir, toolID, toolName, sourceKind, sourceRef, adapterVersion string) (FixtureMeta, map[string]string, error) {
	metaBytes, err := os.ReadFile(filepath.Join(fixtureDir, "meta.json"))
	if err != nil {
		return FixtureMeta{}, nil, fmt.Errorf("read meta.json: %w", err)
	}
	var meta FixtureMeta
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		return FixtureMeta{}, nil, fmt.Errorf("parse meta.json: %w", err)
	}
	if meta.ID == "" {
		meta.ID = toolID
	}
	if meta.ID != toolID {
		return FixtureMeta{}, nil, fmt.Errorf("meta.json id %q does not match adapter id %q", meta.ID, toolID)
	}
	if meta.Name == "" {
		meta.Name = toolName
	}
	if meta.SourceKind == "" {
		meta.SourceKind = sourceKind
	}
	if meta.SourceRef == "" {
		meta.SourceRef = sourceRef
	}
	if meta.AdapterVersion == "" {
		meta.AdapterVersion = adapterVersion
	}
	helpBytes, err := os.ReadFile(filepath.Join(fixtureDir, "help.json"))
	if err != nil {
		return FixtureMeta{}, nil, fmt.Errorf("read help.json: %w", err)
	}
	var texts map[string]string
	if err := json.Unmarshal(helpBytes, &texts); err != nil {
		return FixtureMeta{}, nil, fmt.Errorf("parse help.json: %w", err)
	}
	if len(texts) == 0 {
		return FixtureMeta{}, nil, fmt.Errorf("help.json contains no help texts")
	}
	return meta, texts, nil
}

// SplitPathKey converts a fixture key into an entry path. The empty key is
// the root command and yields an empty path.
func SplitPathKey(key string) []string {
	if key == "" {
		return nil
	}
	return strings.Fields(key)
}

// SortedKeys returns fixture keys in deterministic order.
func SortedKeys(texts map[string]string) []string {
	keys := make([]string, 0, len(texts))
	for key := range texts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// ResolveBinary returns the binary path from an environment override or PATH.
func ResolveBinary(envKey, name string) (string, error) {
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

// WriteFixtures writes meta.json and help.json atomically, creating the
// fixture directory when needed.
func WriteFixtures(fixtureDir string, meta any, texts map[string]string) error {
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
	if err := WriteFileAtomic(filepath.Join(fixtureDir, "meta.json"), append(metaBytes, '\n')); err != nil {
		return err
	}
	return WriteFileAtomic(filepath.Join(fixtureDir, "help.json"), append(helpBytes, '\n'))
}
