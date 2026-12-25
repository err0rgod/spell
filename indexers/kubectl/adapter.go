// Package kubectl indexes the Kubernetes kubectl command tree into the
// spellbook.
//
// Index reads committed fixtures under the package fixtures directory and is
// deterministic and offline. Refresh recaptures those fixtures from a local
// kubectl binary; all binary execution is confined to Refresh.
package kubectl

import (
	"context"
	"strings"

	"spell/internal/helpadapter"
	"spell/internal/helptext"
	"spell/internal/spellbook"
)

// metaFile is shared fixture metadata.
type metaFile = helpadapter.FixtureMeta

// Tool constants for the kubectl adapter.
const (
	toolID     = "kubectl"
	toolName   = "kubectl"
	envBinary  = "SPELL_KUBECTL_BIN"
	sourceKind = "help"
	sourceRef  = "https://kubernetes.io/docs/reference/kubectl/"

	// adapterVersion versions the fixture layout and parser behavior.
	adapterVersion = "1"

	// toolSummary is the one line tool description stored in meta.json.
	toolSummary = "kubectl controls the Kubernetes cluster manager."

	// rootIntent lists extra search keywords for the root command.
	rootIntent = "kubernetes cluster pods"

	// maxExplanation caps the generated explanation length in runes.
	maxExplanation = 2000

	// maxExamples caps the number of captured examples per entry.
	maxExamples = 12
)

// Adapter implements spellbook.Adapter and spellbook.Refresher for kubectl.
type Adapter struct{}

// New returns the kubectl spellbook adapter.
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
		docs[key] = parseHelp(helptext.SanitizePreserveSymbols(texts[key]))
		for _, c := range docs[key].children {
			childKey := strings.Join(append(append([]string{}, helpadapter.SplitPathKey(key)...), c.name), " ")
			if _, exists := listed[childKey]; !exists {
				listed[childKey] = c.summary
			}
		}
	}
	entries := make([]spellbook.Entry, 0, len(keys))
	for _, key := range keys {
		entries = append(entries, buildEntry(meta, helpadapter.SplitPathKey(key), docs[key], listed[key]))
	}
	return spellbook.Result{Tool: meta.ToolInfo(), Entries: entries}, nil
}
