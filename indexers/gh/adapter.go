// Package gh indexes the GitHub CLI (gh) command tree into the spellbook.
//
// Index reads committed fixtures under the package fixtures directory and is
// deterministic and offline. Refresh recaptures those fixtures from a local
// gh binary; all binary execution is confined to Refresh.
package gh

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"spell/internal/spellbook"
)

// Tool constants for the GitHub CLI adapter.
const (
	toolID     = "gh"
	toolName   = "gh"
	envBinary  = "SPELL_GH_BIN"
	sourceKind = "help"
	sourceRef  = "https://cli.github.com/manual"

	// adapterVersion versions the fixture layout and parser behavior.
	adapterVersion = "1"

	// toolSummary is the one line tool description stored in meta.json.
	toolSummary = "Work seamlessly with GitHub from the command line."

	// rootIntent lists extra search keywords for the root command.
	rootIntent = "github"

	// maxExplanation caps the generated explanation length in runes.
	maxExplanation = 2000
)

// Adapter implements spellbook.Adapter and spellbook.Refresher for gh.
type Adapter struct{}

// New returns the gh spellbook adapter.
func New() spellbook.Adapter { return &Adapter{} }

// ID returns the stable tool identifier.
func (a *Adapter) ID() string { return toolID }

// Index parses the committed fixtures and returns the tool result. Entries
// are emitted in sorted fixture key order so repeated runs are identical.
func (a *Adapter) Index(ctx context.Context, fixtureDir string) (spellbook.Result, error) {
	if err := ctx.Err(); err != nil {
		return spellbook.Result{}, err
	}
	meta, texts, err := loadFixtures(fixtureDir)
	if err != nil {
		return spellbook.Result{}, err
	}
	keys := sortedKeys(texts)
	docs := make(map[string]doc, len(keys))
	listed := make(map[string]string, len(keys))
	for _, key := range keys {
		text := sanitizeHelp(texts[key])
		docs[key] = parseHelp(text)
		for _, c := range docs[key].children {
			childKey := pathKey(appendPath(splitPathKey(key), c.name))
			if _, exists := listed[childKey]; !exists {
				listed[childKey] = c.summary
			}
		}
	}
	entries := make([]spellbook.Entry, 0, len(keys))
	for _, key := range keys {
		path := splitPathKey(key)
		entries = append(entries, buildEntry(meta, path, docs[key], listed[key]))
	}
	return spellbook.Result{Tool: meta.toolInfo(), Entries: entries}, nil
}

// metaFile mirrors the fixtures/meta.json document written by Refresh.
type metaFile struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Aliases        []string `json:"aliases,omitempty"`
	Summary        string   `json:"summary,omitempty"`
	Version        string   `json:"version,omitempty"`
	SourceKind     string   `json:"source_kind,omitempty"`
	SourceRef      string   `json:"source_ref,omitempty"`
	AdapterVersion string   `json:"adapter_version,omitempty"`
}

// toolInfo converts the fixture metadata into spellbook tool metadata.
func (m metaFile) toolInfo() spellbook.ToolInfo {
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

// loadFixtures reads meta.json and help.json from fixtureDir. Missing fields
// fall back to the adapter defaults so partial metadata stays usable.
func loadFixtures(fixtureDir string) (metaFile, map[string]string, error) {
	metaBytes, err := os.ReadFile(filepath.Join(fixtureDir, "meta.json"))
	if err != nil {
		return metaFile{}, nil, fmt.Errorf("read meta.json: %w", err)
	}
	var meta metaFile
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		return metaFile{}, nil, fmt.Errorf("parse meta.json: %w", err)
	}
	if meta.ID == "" {
		meta.ID = toolID
	}
	if meta.ID != toolID {
		return metaFile{}, nil, fmt.Errorf("meta.json id %q does not match adapter id %q", meta.ID, toolID)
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
		return metaFile{}, nil, fmt.Errorf("read help.json: %w", err)
	}
	var texts map[string]string
	if err := json.Unmarshal(helpBytes, &texts); err != nil {
		return metaFile{}, nil, fmt.Errorf("parse help.json: %w", err)
	}
	if len(texts) == 0 {
		return metaFile{}, nil, fmt.Errorf("help.json contains no help texts")
	}
	return meta, texts, nil
}

// splitPathKey converts a fixture key into the entry path. The empty key is
// the root command and yields an empty path.
func splitPathKey(key string) []string {
	if key == "" {
		return nil
	}
	return strings.Fields(key)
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

// sortedKeys returns the fixture keys in deterministic order.
func sortedKeys(texts map[string]string) []string {
	keys := make([]string, 0, len(texts))
	for key := range texts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
