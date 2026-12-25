// Package gh indexes the GitHub CLI (gh) command tree into the spellbook.
//
// Index reads committed fixtures under the package fixtures directory and is
// deterministic and offline. Refresh recaptures those fixtures from a local
// gh binary; all binary execution is confined to Refresh.
package gh

import (
	"context"
	"strings"

	"spell/internal/helpadapter"
	"spell/internal/helptext"
	"spell/internal/spellbook"
)

// metaFile is shared fixture metadata.
type metaFile = helpadapter.FixtureMeta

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
	meta, texts, err := helpadapter.LoadFixtures(fixtureDir, toolID, toolName, sourceKind, sourceRef, adapterVersion)
	if err != nil {
		return spellbook.Result{}, err
	}
	keys := helpadapter.SortedKeys(texts)
	docs := make(map[string]doc, len(keys))
	listed := make(map[string]string, len(keys))
	for _, key := range keys {
		text := helptext.SanitizePreserveSymbols(texts[key])
		docs[key] = parseHelp(text)
		for _, c := range docs[key].children {
			childKey := pathKey(appendPath(helpadapter.SplitPathKey(key), c.name))
			if _, exists := listed[childKey]; !exists {
				listed[childKey] = c.summary
			}
		}
	}
	entries := make([]spellbook.Entry, 0, len(keys))
	for _, key := range keys {
		path := helpadapter.SplitPathKey(key)
		entries = append(entries, buildEntry(meta, path, docs[key], listed[key]))
	}
	return spellbook.Result{Tool: meta.ToolInfo(), Entries: entries}, nil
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
