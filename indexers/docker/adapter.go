// Package docker indexes the Docker CLI command tree into the spellbook,
// including plugin commands such as compose and buildx.
//
// Index reads committed fixtures under the package fixtures directory and is
// deterministic and offline. Refresh recaptures those fixtures from a local
// docker binary without requiring a running daemon; all binary execution is
// confined to Refresh.
package docker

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

// Tool constants for the Docker CLI adapter.
const (
	toolID     = "docker"
	toolName   = "docker"
	envBinary  = "SPELL_DOCKER_BIN"
	sourceKind = "help"
	sourceRef  = "https://docs.docker.com/reference/cli/docker/"

	// adapterVersion versions the fixture layout and parser behavior.
	adapterVersion = "1"

	// toolSummary is the one line tool description stored in meta.json.
	toolSummary = "A self-sufficient runtime for containers"

	// rootIntent lists extra search keywords for the root command.
	rootIntent = "container image"

	// maxExplanation caps the generated explanation length in runes.
	maxExplanation = 2000
)

// Adapter implements spellbook.Adapter and spellbook.Refresher for docker.
type Adapter struct{}

// New returns the docker spellbook adapter.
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
	listedPlugin := make(map[string]bool, len(keys))
	for _, key := range keys {
		docs[key] = parseHelp(sanitizeHelp(texts[key]))
		for _, c := range docs[key].children {
			childKey := strings.Join(append(append([]string{}, splitPathKey(key)...), c.name), " ")
			if _, exists := listed[childKey]; !exists {
				listed[childKey] = c.summary
			}
			if c.plugin {
				listedPlugin[childKey] = true
			}
		}
	}
	entries := make([]spellbook.Entry, 0, len(keys))
	for _, key := range keys {
		path := splitPathKey(key)
		entries = append(entries, buildEntry(meta, path, docs[key], listed[key], listedPlugin[pathKey(path)]))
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

// sortedKeys returns the fixture keys in deterministic order.
func sortedKeys(texts map[string]string) []string {
	keys := make([]string, 0, len(texts))
	for key := range texts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
