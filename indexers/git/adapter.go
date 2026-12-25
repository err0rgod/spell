// Package git indexes the installed git command line from captured help
// fixtures. Refresh captures help text from a local git binary into the
// fixture files; Index parses those fixtures offline and deterministically,
// producing one spellbook entry per git command plus a root entry.
package git

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"spell/internal/helptext"
	"spell/internal/spellbook"
)

// Stable identifiers used in generated spellbook data.
const (
	toolID         = "git"
	toolName       = "git"
	toolSummary    = "Distributed version control system"
	entrySourceRef = "fixture:git"
	// adapterVersionFallback is used when the fixtures predate the version
	// field in meta.json.
	adapterVersionFallback = "1"
	// explanationLimit caps the normalized help body stored per entry.
	explanationLimit = 2000
	// rootIntent is the deterministic search vocabulary for the root entry.
	rootIntent = "version control scm repository"
)

// Adapter indexes git commands from committed fixtures. The zero value is
// ready to use.
type Adapter struct{}

// New returns the git adapter. The returned pointer implements both
// spellbook.Adapter and spellbook.Refresher.
func New() spellbook.Adapter { return &Adapter{} }

// ID returns the stable tool identifier.
func (a *Adapter) ID() string { return toolID }

// Index parses fixtures in fixtureDir and returns the tool metadata and one
// entry per git command plus a root entry. It reads only fixtureDir, never
// executes git, and never accesses the network.
func (a *Adapter) Index(ctx context.Context, fixtureDir string) (spellbook.Result, error) {
	meta, err := loadMeta(fixtureDir)
	if err != nil {
		return spellbook.Result{}, err
	}
	help, err := loadHelp(fixtureDir)
	if err != nil {
		return spellbook.Result{}, err
	}
	examples, err := loadExamples(fixtureDir)
	if err != nil {
		return spellbook.Result{}, err
	}

	entries := make([]spellbook.Entry, 0, len(help)+1)
	entries = append(entries, rootEntry(help[""]))

	cmds := make([]string, 0, len(help))
	for cmd := range help {
		if cmd != "" {
			cmds = append(cmds, cmd)
		}
	}
	sort.Strings(cmds)
	for _, cmd := range cmds {
		if err := ctx.Err(); err != nil {
			return spellbook.Result{}, err
		}
		e, err := buildEntry(cmd, help[cmd], meta)
		if err != nil {
			return spellbook.Result{}, err
		}
		if ex := examples[cmd]; len(ex) > 0 {
			e.Examples = ex
			e.Normalize()
		}
		entries = append(entries, e)
	}
	if err := checkUniqueIDs(entries); err != nil {
		return spellbook.Result{}, err
	}

	version := meta.Version
	if version == "" {
		version = "unknown"
	}
	adapterVersion := meta.AdapterVersion
	if adapterVersion == "" {
		adapterVersion = adapterVersionFallback
	}
	return spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID:             toolID,
			Name:           toolName,
			Summary:        toolSummary,
			Version:        version,
			SourceKind:     meta.SourceKind,
			SourceRef:      meta.SourceRef,
			AdapterVersion: adapterVersion,
		},
		Entries: entries,
	}, nil
}

// rootEntry builds the entry for the bare "git" command. The summary is fixed
// so the root entry stays stable even if the captured root help changes.
func rootEntry(text string) spellbook.Entry {
	p := parseHelp(text)
	e := spellbook.Entry{
		ID:          spellbook.NewID(toolID),
		Tool:        toolID,
		Summary:     toolSummary,
		Intent:      rootIntent,
		Explanation: explain(text, toolSummary),
		Synopsis:    p.Synopsis,
		Usage:       p.Usage,
		SourceRef:   entrySourceRef,
	}
	e.Normalize()
	return e
}

// buildEntry builds the spellbook entry for one git command from its captured
// help text.
func buildEntry(cmd, text string, meta fixtureMeta) (spellbook.Entry, error) {
	p := parseHelp(text)
	summary := strings.TrimSpace(meta.Descriptions[cmd])
	if summary == "" {
		summary = proseSummary(text)
	}
	if summary == "" {
		summary = humanize(cmd)
	}
	e := spellbook.Entry{
		ID:          spellbook.NewID(toolID, cmd),
		Tool:        toolID,
		Path:        []string{cmd},
		Summary:     summary,
		Intent:      intentFor(cmd),
		Explanation: explain(text, summary),
		Synopsis:    p.Synopsis,
		Usage:       p.Usage,
		Flags:       p.Flags,
		RiskHints:   riskHints(cmd, p.Flags),
		SourceRef:   entrySourceRef,
	}
	e.Normalize()
	if err := e.Validate(); err != nil {
		return e, fmt.Errorf("git %s: %w", cmd, err)
	}
	return e, nil
}

// checkUniqueIDs verifies that no two entries share an ID, which would break
// the spellbook database primary key.
func checkUniqueIDs(entries []spellbook.Entry) error {
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		if seen[e.ID] {
			return fmt.Errorf("duplicate entry id %q", e.ID)
		}
		seen[e.ID] = true
	}
	return nil
}

// examplesFile mirrors the optional fixtures/examples.json file. Some git
// short help pages omit examples that are documented in the local git manual;
// this fixture stores canonical examples for those commands.
type examplesFile struct {
	Examples map[string][]spellbook.Example `json:"examples"`
}

// loadExamples reads optional fixtures/examples.json. Missing files are
// allowed so older fixture sets remain valid.
func loadExamples(fixtureDir string) (map[string][]spellbook.Example, error) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "examples.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read examples.json: %w", err)
	}
	var parsed examplesFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("parse examples.json: %w", err)
	}
	return parsed.Examples, nil
}

// humanize turns a command path into a readable phrase, for example
// "format-patch" becomes "format patch".
func humanize(cmd string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(cmd, "-", " ")), " ")
}

// explain normalizes the captured help body into a single-line paragraph
// capped at explanationLimit characters, falling back to summary when the
// help text is empty.
func explain(text, summary string) string {
	normalized := strings.Join(strings.Fields(text), " ")
	if normalized == "" {
		return summary
	}
	return truncateText(normalized, explanationLimit)
}

// truncateText cuts s to at most limit characters on a rune boundary,
// preferring a word boundary.
func truncateText(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	cut := runes[:limit]
	text := string(cut)
	if i := strings.LastIndexByte(text, ' '); i > limit/2 {
		text = text[:i]
	}
	return strings.TrimRight(text, " ,;.")
}

// proseSummary extracts the first plain-language paragraph from captured help
// for tools that print prose instead of structured usage, such as git lfs.
// Usage lines, options, table rows, and headings never qualify, so commands
// without prose fall back to the humanized command name.
func proseSummary(text string) string {
	var paragraph []string
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			if len(paragraph) > 0 {
				break
			}
			continue
		}
		if !isProseLine(raw, line) {
			if len(paragraph) > 0 {
				break
			}
			continue
		}
		paragraph = append(paragraph, line)
	}
	if len(paragraph) == 0 {
		return ""
	}
	return helptext.FirstSentence(strings.Join(paragraph, " "))
}

// isProseLine reports whether a line is a plain prose sentence rather than a
// usage line, option, table row, or heading.
func isProseLine(raw, line string) bool {
	if strings.Contains(line, "  ") {
		return false // aligned table row
	}
	if strings.HasPrefix(line, "-") || strings.HasPrefix(line, "<") ||
		strings.HasPrefix(line, "[") || strings.HasPrefix(line, "`") {
		return false
	}
	if strings.HasSuffix(line, ":") {
		return false // section heading
	}
	if isIndented(raw) {
		return false
	}
	lower := strings.ToLower(line)
	if strings.HasPrefix(lower, "usage:") || strings.HasPrefix(lower, "or:") {
		return false
	}
	if strings.HasPrefix(lower, "git ") || strings.HasPrefix(lower, "git-") {
		// Command synopsis lines contain placeholders or option brackets;
		// prose such as "Git LFS is a system ..." does not.
		if strings.ContainsAny(line, "[<") {
			return false
		}
	}
	return len([]rune(line)) >= 15
}

// intentFor returns the deterministic intent keywords for a command: the
// humanized path words followed by curated synonyms for common workflows.
func intentFor(cmd string) string {
	parts := make([]string, 0, 8)
	add := func(s string) {
		for _, w := range strings.Fields(s) {
			if !containsWord(parts, w) {
				parts = append(parts, w)
			}
		}
	}
	add(humanize(cmd))
	add(intentSynonyms[cmd])
	return strings.Join(parts, " ")
}

func containsWord(list []string, word string) bool {
	for _, w := range list {
		if w == word {
			return true
		}
	}
	return false
}

// intentSynonyms adds deterministic search vocabulary for the most common git
// workflows. Keys are command paths as listed by git --list-cmds.
var intentSynonyms = map[string]string{
	"add":           "add stage track changes",
	"am":            "am apply mailbox patch email",
	"archive":       "archive export tar zip",
	"apply":         "apply patch changes",
	"bisect":        "bisect binary search find bug regression",
	"blame":         "blame annotate author line history",
	"branch":        "branch create list delete remove",
	"bundle":        "bundle archive transfer pack",
	"cat-file":      "cat inspect object content type",
	"checkout":      "checkout switch branch restore",
	"cherry-pick":   "cherry pick apply copy commit",
	"clean":         "clean delete remove untracked",
	"clone":         "clone copy download repository remote",
	"commit":        "commit save changes message amend",
	"config":        "config configuration settings options",
	"describe":      "describe name tag version",
	"diff":          "diff compare changes",
	"fetch":         "fetch download remote update refs",
	"filter-branch": "filter rewrite history branch",
	"format-patch":  "format patch email export",
	"gc":            "gc garbage collect optimize cleanup prune",
	"grep":          "grep search find pattern",
	"hash-object":   "hash compute object id checksum",
	"init":          "init create initialize repository new",
	"log":           "history log commits show",
	"ls-files":      "ls list tracked files index",
	"ls-remote":     "ls list remote refs branches",
	"merge":         "merge combine integrate branches",
	"mv":            "move rename files",
	"notes":         "notes annotate metadata",
	"prune":         "prune cleanup delete unreachable",
	"pull":          "pull download integrate update remote",
	"push":          "push upload publish remote force",
	"rebase":        "rebase replay rewrite history",
	"reflog":        "reflog recover history references",
	"remote":        "remote origin upstream manage repository",
	"reset":         "reset undo unstage revert discard commit",
	"restore":       "restore discard recover unstage",
	"revert":        "revert undo commit rollback",
	"rev-parse":     "rev parse revision hash query",
	"rm":            "rm delete remove files",
	"range-diff":    "range diff compare ranges",
	"shortlog":      "shortlog summarize authors log",
	"show":          "show inspect display object commit",
	"stash":         "stash save changes temporarily",
	"status":        "status show state changes",
	"switch":        "switch change branch create",
	"tag":           "tag label release mark list",
	"worktree":      "worktree working tree add multiple",
}

// destructiveCommands always receive the destructive risk hint. Every entry
// here verifiably deletes or overwrites data on its own.
var destructiveCommands = map[string]bool{
	"checkout":      true, // git checkout --hard discards working tree changes
	"clean":         true,
	"filter-branch": true,
	"gc":            true, // prunes unreachable objects
	"prune":         true,
	"push":          true, // force push rewrites remote history
	"repack":        true, // repack -d removes redundant packs
	"reset":         true, // git reset --hard discards changes
	"restore":       true, // discards working tree changes
	"rm":            true,
	"update-ref":    true, // update-ref -d deletes refs
}

// destructiveFlagNames mark entries destructive when one of their flags can
// delete or overwrite data. Names are matched exactly; negatable options are
// already normalized to their bare name by the parser.
var destructiveFlagNames = map[string]bool{
	"clear":            true,
	"delete":           true,
	"delete-force":     true,
	"discard":          true,
	"drop":             true,
	"expire":           true,
	"force":            true,
	"force-with-lease": true,
	"hard":             true,
	"prune":            true,
	"remove":           true,
}

// riskHints returns the deterministic risk hints for an entry. An entry is
// destructive when its verb is destructive or when it documents a flag that
// deletes, resets hard, forces, or prunes.
func riskHints(cmd string, flags []spellbook.Flag) []string {
	if destructiveCommands[cmd] {
		return []string{"destructive"}
	}
	for _, f := range flags {
		if destructiveFlagNames[f.Name] {
			return []string{"destructive"}
		}
	}
	return nil
}
