// Package az indexes the Azure CLI ("az") into spellbook entries from
// committed help-text fixtures.
//
// Fixture model:
//
//	fixtures/meta.json  pinned azure-cli version, snapshot date, capture notes
//	fixtures/help.json  JSON object mapping a command path ("" is the root
//	                    "az" help page) to the sanitized help text captured
//	                    from the pinned azure-cli installation
//
// Index is deterministic and offline: it parses only those files and never
// runs the az binary or touches the network. Recapture belongs to Refresh,
// which re-runs the pinned install documented in refresh.go.
//
// Parsing rules follow the documented az help layout:
//
//	Group
//	    az vm : Manage Linux or Windows virtual machines.
//	Subgroups:
//	    application : Manage applications for VM.
//	Commands:
//	    create : Create an Azure Virtual Machine.
//
// and, for leaf pages:
//
//	Command
//	    az vm list : List details of Virtual Machines.
//	        Long description continuation lines.
//	Arguments
//	    --resource-group -g : Name of resource group.
//	Global Arguments
//	    --debug : Increase logging verbosity to show all debug logs.
//	Examples
//	    List all VMs.
//	        az vm list
//
// Section headers are unindented lines; content is indented. Flag lines are
// indented exactly four spaces and start with "--"; deeper indented lines
// wrap the previous description.
//
// Flag types are deliberately conservative: az help does not mark whether an
// argument takes a value, so Flag.Type is left empty for value-taking-unknown
// arguments. Type is set to "bool" only where the no-value form is certain:
// the four global no-value flags (--debug, --help, --only-show-errors,
// --verbose) and arguments whose description explicitly states that no value
// is taken.
//
// In addition to one entry per captured page, Index emits summary-only
// entries for children listed in the "Subgroups:" and "Commands:" sections of
// captured group pages when their own page was not captured. Those entries
// carry the documented one-line description, no flags, and are grounded in
// the captured group page text.
package az

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"spell/internal/spellbook"
)

// toolID is the stable tool identifier and command prefix.
const toolID = "az"

// fixture file names inside the fixture directory.
const (
	metaFile = "meta.json"
	helpFile = "help.json"
)

// maxExplanation bounds the Explanation field, matching the adapter
// conventions in docs/adding-a-tool.md.
const maxExplanation = 2000

// fixtureMeta mirrors fixtures/meta.json.
type fixtureMeta struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Summary        string `json:"summary"`
	Version        string `json:"version"`
	SourceKind     string `json:"source_kind"`
	SourceRef      string `json:"source_ref"`
	SnapshotDate   string `json:"snapshot_date"`
	AdapterVersion string `json:"adapter_version"`
	Notes          string `json:"notes"`
}

// Adapter implements spellbook.Adapter and spellbook.Refresher for az.
type Adapter struct{}

// New returns the az adapter.
func New() *Adapter { return &Adapter{} }

// ID returns the stable tool identifier.
func (a *Adapter) ID() string { return toolID }

// Index parses the committed fixtures into spellbook entries. It never
// executes the az binary and performs no network access.
func (a *Adapter) Index(ctx context.Context, fixtureDir string) (spellbook.Result, error) {
	meta, err := readMeta(fixtureDir)
	if err != nil {
		return spellbook.Result{}, err
	}
	pages, err := readHelp(fixtureDir)
	if err != nil {
		return spellbook.Result{}, err
	}

	res := spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID:             meta.ID,
			Name:           meta.Name,
			Summary:        meta.Summary,
			Version:        meta.Version,
			SourceKind:     meta.SourceKind,
			SourceRef:      meta.SourceRef,
			AdapterVersion: meta.AdapterVersion,
		},
	}
	if res.Tool.ID == "" {
		res.Tool.ID = toolID
	}
	if res.Tool.Name == "" {
		res.Tool.Name = toolID
	}
	if res.Tool.AdapterVersion == "" {
		res.Tool.AdapterVersion = "1"
	}

	paths := make([]string, 0, len(pages))
	for p := range pages {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	docs := make(map[string]*helpDoc, len(paths))
	for _, p := range paths {
		docs[p] = parseHelp(pages[p])
	}

	for _, p := range paths {
		res.Entries = append(res.Entries, buildEntry(p, docs[p], meta))
	}

	// Summary-only entries for children of captured group pages whose own
	// page was not captured. Keeps search coverage broad within the
	// documented capture budget.
	for _, p := range paths {
		parent := docs[p]
		if parent.Kind != groupKind {
			continue
		}
		for _, child := range parent.Children {
			childPath := child.name
			if p != "" {
				childPath = p + " " + child.name
			}
			if _, ok := pages[childPath]; ok {
				continue
			}
			res.Entries = append(res.Entries, buildChildEntry(childPath, child, meta))
		}
	}

	return res, nil
}

// readMeta loads fixtures/meta.json.
func readMeta(fixtureDir string) (fixtureMeta, error) {
	raw, err := os.ReadFile(filepath.Join(fixtureDir, metaFile))
	if err != nil {
		return fixtureMeta{}, fmt.Errorf("az: read %s: %w", metaFile, err)
	}
	var meta fixtureMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return fixtureMeta{}, fmt.Errorf("az: parse %s: %w", metaFile, err)
	}
	return meta, nil
}

// readHelp loads fixtures/help.json.
func readHelp(fixtureDir string) (map[string]string, error) {
	raw, err := os.ReadFile(filepath.Join(fixtureDir, helpFile))
	if err != nil {
		return nil, fmt.Errorf("az: read %s: %w", helpFile, err)
	}
	var pages map[string]string
	if err := json.Unmarshal(raw, &pages); err != nil {
		return nil, fmt.Errorf("az: parse %s: %w", helpFile, err)
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("az: %s contains no captured pages", helpFile)
	}
	return pages, nil
}

// pathTokens splits a fixture key into entry path tokens.
func pathTokens(path string) []string {
	if path == "" {
		return nil
	}
	return strings.Fields(path)
}

// buildEntry converts one captured help page into an entry.
func buildEntry(path string, doc *helpDoc, meta fixtureMeta) spellbook.Entry {
	e := spellbook.Entry{
		ID:        spellbook.NewID(toolID, pathTokens(path)...),
		Tool:      toolID,
		Path:      pathTokens(path),
		SourceRef: meta.SourceRef,
	}
	e.Summary = doc.Summary
	if e.Summary == "" {
		if path == "" {
			e.Summary = meta.Summary
		} else {
			e.Summary = humanizePath(path)
		}
	}
	long := doc.LongDesc
	if long == "" {
		long = doc.Summary
	}
	e.Explanation = truncateRunes(long, maxExplanation)
	if e.Explanation == "" {
		e.Explanation = e.Summary
	}
	for _, f := range doc.Args {
		e.Flags = append(e.Flags, spellbook.Flag{
			Name:        f.Name,
			Short:       f.Short,
			Type:        flagType(f.Name, f.Desc),
			Description: f.Desc,
			Default:     defaultValue(f.Desc),
		})
	}
	for _, f := range doc.Global {
		if flagPresent(e.Flags, f.Name) {
			continue
		}
		e.Flags = append(e.Flags, spellbook.Flag{
			Name:        f.Name,
			Short:       f.Short,
			Type:        flagType(f.Name, f.Desc),
			Description: f.Desc,
			Global:      true,
		})
	}
	for _, ex := range doc.Examples {
		e.Examples = append(e.Examples, spellbook.Example{
			Command:     ex.Command,
			Description: ex.Desc,
		})
	}
	e.Intent = intentFor(path)
	e.RiskHints = riskHints(path)
	return e
}

// buildChildEntry creates a summary-only entry for a child listed on a
// captured group page. It carries no flags, examples, or synopsis because
// none were captured for it.
func buildChildEntry(path string, child namedSummary, meta fixtureMeta) spellbook.Entry {
	e := spellbook.Entry{
		ID:        spellbook.NewID(toolID, pathTokens(path)...),
		Tool:      toolID,
		Path:      pathTokens(path),
		SourceRef: meta.SourceRef,
	}
	e.Summary = firstSentence(child.Summary)
	if e.Summary == "" {
		e.Summary = humanizePath(path)
	}
	e.Explanation = truncateRunes(child.Summary, maxExplanation)
	if e.Explanation == "" {
		e.Explanation = e.Summary
	}
	e.Intent = intentFor(path)
	e.RiskHints = riskHints(path)
	return e
}

// flagPresent reports whether flags already contains name.
func flagPresent(flags []spellbook.Flag, name string) bool {
	for _, f := range flags {
		if f.Name == name {
			return true
		}
	}
	return false
}

// humanizePath renders a path as a readable summary fallback.
func humanizePath(path string) string {
	words := pathWords(path)
	if len(words) == 0 {
		return "az"
	}
	return "Azure CLI command: " + strings.Join(words, " ")
}

// truncateRunes cuts s to at most max runes without splitting a rune.
func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return strings.TrimSpace(string(runes[:max])) + "..."
}

// defaultValue extracts a trailing "Default: X" marker from an argument
// description. az documents defaults inline; the marker is kept in the
// description as well. Only plausible literal values are accepted; the
// marker sometimes appears in prose where the following word is not a
// default value.
func defaultValue(desc string) string {
	const marker = "Default: "
	idx := strings.LastIndex(desc, marker)
	if idx < 0 {
		return ""
	}
	rest := desc[idx+len(marker):]
	rest = strings.TrimPrefix(rest, "\"")
	end := strings.IndexAny(rest, " .\"")
	if end < 0 {
		end = len(rest)
	}
	value := strings.TrimSpace(rest[:end])
	if !defaultTokenRE.MatchString(value) {
		return ""
	}
	return value
}

// defaultTokenRE restricts extracted default values to plain literal tokens.
var defaultTokenRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// globalNoValueFlags are the az global arguments that never take a value.
// az help does not otherwise mark no-value arguments.
var globalNoValueFlags = map[string]bool{
	"debug":            true,
	"help":             true,
	"only-show-errors": true,
	"verbose":          true,
}

// noValuePhrases are explicit description phrases that state an argument
// takes no value. Used to set Flag.Type "bool" where the source is explicit.
var noValuePhrases = []string{
	"takes no value",
	"does not take a value",
	"does not accept a value",
	"accepts no value",
	"no value required",
}

// flagType decides Flag.Type for one argument. Value-taking is unknown from
// az help text, so the type stays empty unless the no-value form is certain.
func flagType(name, desc string) string {
	lower := strings.ToLower(desc)
	for _, phrase := range noValuePhrases {
		if strings.Contains(lower, phrase) {
			return "bool"
		}
	}
	if globalNoValueFlags[name] {
		return "bool"
	}
	return ""
}
