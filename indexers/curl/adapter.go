// Package curl indexes the curl command line tool into the spellbook.
//
// curl has no subcommands, so the adapter produces a single root entry with
// the full option list. Index reads committed fixtures under the package
// fixtures directory and is deterministic and offline. Refresh recaptures
// those fixtures from a local curl binary; all binary execution is confined
// to Refresh.
package curl

import (
	"context"

	"spell/internal/helpadapter"
	"spell/internal/helptext"
	"spell/internal/spellbook"
)

// metaFile is shared fixture metadata.
type metaFile = helpadapter.FixtureMeta

// Tool constants for the curl adapter.
const (
	toolID     = "curl"
	toolName   = "curl"
	envBinary  = "SPELL_CURL_BIN"
	sourceKind = "help"
	sourceRef  = "https://curl.se/docs/manpage.html"

	// adapterVersion versions the fixture layout and parser behavior.
	adapterVersion = "1"

	// toolSummary is the one line tool description stored in meta.json.
	toolSummary = "Transfer data from or to a server"

	// rootIntent lists the search keywords for the root command.
	rootIntent = "http request download upload api rest json header auth proxy cookies ssl form"

	// maxExplanation caps the generated explanation length in runes.
	maxExplanation = 2000
)

// Adapter implements spellbook.Adapter and spellbook.Refresher for curl.
type Adapter struct{}

// New returns the curl spellbook adapter.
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
	entries := make([]spellbook.Entry, 0, len(keys))
	for _, key := range keys {
		text := helptext.SanitizePreserveSymbols(texts[key])
		entries = append(entries, buildEntry(meta, helpadapter.SplitPathKey(key), parseHelp(text)))
	}
	return spellbook.Result{Tool: meta.ToolInfo(), Entries: entries}, nil
}
