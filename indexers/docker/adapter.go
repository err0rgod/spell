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
	"strings"

	"spell/internal/helpadapter"
	"spell/internal/helptext"
	"spell/internal/spellbook"
)

// metaFile is shared fixture metadata.
type metaFile = helpadapter.FixtureMeta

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
	meta, texts, err := helpadapter.LoadFixtures(fixtureDir, toolID, toolName, sourceKind, sourceRef, adapterVersion)
	if err != nil {
		return spellbook.Result{}, err
	}
	keys := helpadapter.SortedKeys(texts)
	docs := make(map[string]doc, len(keys))
	listed := make(map[string]string, len(keys))
	listedPlugin := make(map[string]bool, len(keys))
	for _, key := range keys {
		docs[key] = parseHelp(helptext.SanitizePreserveSymbols(texts[key]))
		for _, c := range docs[key].children {
			childKey := strings.Join(append(append([]string{}, helpadapter.SplitPathKey(key)...), c.name), " ")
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
		path := helpadapter.SplitPathKey(key)
		entries = append(entries, buildEntry(meta, path, docs[key], listed[key], listedPlugin[pathKey(path)]))
	}
	return spellbook.Result{Tool: meta.ToolInfo(), Entries: entries}, nil
}
