package gcloud

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"spell/internal/spellbook"
)

// toolID is the stable tool identifier and command prefix.
const toolID = "gcloud"

// fixture file names inside the fixture directory.
const (
	metaFile = "meta.json"
	helpFile = "help.json"
)

// maxExplanation bounds the Explanation field, matching the adapter
// conventions in docs/adding-a-tool.md.
const maxExplanation = 2000

// fallbackWideFlags is the minimum global flag set asserted when the fixture
// pages carry no wide flag lists. It matches the documented gcloud wide
// flag set on the snapshot date.
var fallbackWideFlags = []string{
	"account", "billing-project", "configuration", "flags-file", "flatten",
	"format", "help", "impersonate-service-account", "log-http", "project",
	"quiet", "trace-token", "user-output-enabled", "verbosity",
}

// wideFlagFallbackDesc describes wide flags that appear in page lists but
// lack a definition on the captured root page.
const wideFlagFallbackDesc = "Google Cloud SDK wide flag shared by all gcloud commands. Run gcloud help for details."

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

// Adapter implements spellbook.Adapter and spellbook.Refresher for gcloud.
type Adapter struct{}

// New returns the gcloud adapter.
func New() *Adapter { return &Adapter{} }

// ID returns the stable tool identifier.
func (a *Adapter) ID() string { return toolID }

// Index parses the committed fixtures into spellbook entries. It performs no
// network access; the reference pages were captured by Refresh.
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

	docs := make(map[string]*docsDoc, len(paths))
	for _, p := range paths {
		docs[p] = parseDocsText(pages[p])
	}

	// The shared wide flag set: names listed on captured pages, descriptions
	// grounded in the root reference page's GLOBAL FLAGS definitions.
	wideFlags := buildWideFlags(docs)

	for _, p := range paths {
		res.Entries = append(res.Entries, buildEntry(p, docs[p], wideFlags, meta))
	}
	seenChild := make(map[string]bool)
	pagePaths := make(map[string]bool, len(pages))
	for p := range pages {
		pagePaths[canonicalPath(p)] = true
	}
	for _, p := range paths {
		parent := docs[p]
		for _, child := range parent.Children {
			childPath := canonicalPath(child.name)
			if parentPath := canonicalPath(p); parentPath != "" {
				childPath = parentPath + " " + childPath
			}
			if pagePaths[childPath] {
				continue
			}
			if seenChild[childPath] {
				continue
			}
			seenChild[childPath] = true
			res.Entries = append(res.Entries, buildChildEntry(childPath, child, meta))
		}
	}

	return res, nil
}

// readMeta loads fixtures/meta.json.
func readMeta(fixtureDir string) (fixtureMeta, error) {
	raw, err := os.ReadFile(filepath.Join(fixtureDir, metaFile))
	if err != nil {
		return fixtureMeta{}, fmt.Errorf("gcloud: read %s: %w", metaFile, err)
	}
	var meta fixtureMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return fixtureMeta{}, fmt.Errorf("gcloud: parse %s: %w", metaFile, err)
	}
	return meta, nil
}

// readHelp loads fixtures/help.json.
func readHelp(fixtureDir string) (map[string]string, error) {
	raw, err := os.ReadFile(filepath.Join(fixtureDir, helpFile))
	if err != nil {
		return nil, fmt.Errorf("gcloud: read %s: %w", helpFile, err)
	}
	var pages map[string]string
	if err := json.Unmarshal(raw, &pages); err != nil {
		return nil, fmt.Errorf("gcloud: parse %s: %w", helpFile, err)
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("gcloud: %s contains no captured pages", helpFile)
	}
	return pages, nil
}

// pathTokens splits a fixture key into entry path tokens. Fixture keys are
// slash-separated reference paths such as "compute/instances/list"; a space
// is also accepted as a separator so child paths assembled from captured
// group listings normalize the same way.
func pathTokens(path string) []string {
	if path == "" {
		return nil
	}
	var out []string
	for _, tok := range strings.Fields(path) {
		for _, part := range strings.Split(tok, "/") {
			if part != "" {
				out = append(out, part)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// canonicalPath converts a fixture key or assembled child path into the
// space-separated form used by docsDoc children and page lookups.
func canonicalPath(path string) string {
	return strings.Join(pathTokens(path), " ")
}

// buildWideFlags derives the global flag set applied to every entry from the
// captured pages: names are the union of the GCLOUD WIDE FLAGS lists, and
// descriptions come from the root reference page's GLOBAL FLAGS and OTHER
// FLAGS definitions.
func buildWideFlags(docs map[string]*docsDoc) []spellbook.Flag {
	names := map[string]bool{}
	for _, doc := range docs {
		for _, n := range doc.WideFlagNames {
			names[n] = true
		}
	}
	if len(names) == 0 {
		for _, n := range fallbackWideFlags {
			names[n] = true
		}
	}
	var defs map[string]spellbook.Flag
	if root := docs[""]; root != nil {
		defs = map[string]spellbook.Flag{}
		for _, f := range root.GlobalDefs {
			defs[f.Name] = f
		}
		// The root page also documents a few wide flags under OTHER FLAGS
		// (for example --access-token-file); their definitions are
		// grounded and usable for the shared set.
		for _, f := range root.Flags {
			if _, ok := defs[f.Name]; !ok {
				defs[f.Name] = f
			}
		}
	}
	out := make([]spellbook.Flag, 0, len(names))
	for n := range names {
		f := spellbook.Flag{Name: n, Global: true}
		if def, ok := defs[n]; ok {
			f.Description = def.Description
			f.Type = def.Type
			f.Default = def.Default
			f.Short = def.Short
		}
		if f.Description == "" {
			f.Description = wideFlagFallbackDesc
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// buildEntry converts one captured reference page into an entry.
func buildEntry(path string, doc *docsDoc, wideFlags []spellbook.Flag, meta fixtureMeta) spellbook.Entry {
	e := spellbook.Entry{
		ID:        spellbook.NewID(toolID, pathTokens(path)...),
		Tool:      toolID,
		Path:      pathTokens(path),
		SourceRef: pageURL(path),
	}
	e.Summary = doc.Summary
	if e.Summary == "" {
		if path == "" {
			e.Summary = meta.Summary
		} else {
			e.Summary = humanizePath(path)
		}
	}
	if desc := strings.Join(doc.Description, " "); desc != "" {
		e.Explanation = truncateRunes(desc, maxExplanation)
	}
	if e.Explanation == "" {
		e.Explanation = e.Summary
	}
	if doc.Synopsis != "" {
		e.Synopsis = doc.Synopsis
		e.Usage = []string{doc.Synopsis}
	}
	for _, a := range doc.Args {
		e.Args = append(e.Args, spellbook.Arg{
			Name:        a.Name,
			Required:    a.Required,
			Variadic:    a.Variadic,
			Description: a.Description,
		})
	}
	local := map[string]bool{}
	for _, f := range doc.Flags {
		local[f.Name] = true
		e.Flags = append(e.Flags, f)
	}
	for _, f := range doc.GlobalDefs {
		if local[f.Name] {
			continue
		}
		local[f.Name] = true
		e.Flags = append(e.Flags, f)
	}
	for _, f := range wideFlags {
		if local[f.Name] {
			continue
		}
		local[f.Name] = true
		e.Flags = append(e.Flags, f)
	}
	for _, ex := range doc.Examples {
		e.Examples = append(e.Examples, spellbook.Example{
			Command:     ex.Command,
			Description: ex.Description,
		})
	}
	e.Intent = intentFor(path)
	e.RiskHints = riskHints(path)
	return e
}

// buildChildEntry creates a summary-only entry for a child listed on a
// captured group page. It carries no flags or synopsis because its own page
// was not captured.
func buildChildEntry(path string, child namedSummary, meta fixtureMeta) spellbook.Entry {
	e := spellbook.Entry{
		ID:        spellbook.NewID(toolID, pathTokens(path)...),
		Tool:      toolID,
		Path:      pathTokens(path),
		SourceRef: pageURL(path),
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

// parseFlagHeader parses a flag definition header line such as
// "--regexp=REGEXP, -r REGEXP", "--[no-]async", "--uri", or
// "--reservation-affinity=RESERVATION_AFFINITY; default=\"any\"".
func parseFlagHeader(header string) (spellbook.Flag, bool) {
	header = strings.TrimSpace(header)
	if !strings.HasPrefix(header, "--") {
		return spellbook.Flag{}, false
	}
	f := spellbook.Flag{}

	// Extract an explicit default marker.
	if m := defaultRE.FindStringSubmatch(header); m != nil {
		switch {
		case m[1] != "":
			f.Default = m[1]
		case m[2] != "":
			f.Default = m[2]
		case m[3] != "":
			f.Default = m[3]
		}
		header = strings.TrimSpace(strings.Replace(header, m[0], " ", 1))
	}

	// Split off a short alias segment such as "-r REGEXP", "-q", or
	// "-L | --json". The long form is always the first comma-separated
	// segment; later segments may carry one-character aliases with an
	// optional placeholder or an alternative long spelling.
	segments := strings.Split(header, ", ")
	long := strings.TrimSpace(segments[0])
	for _, seg := range segments[1:] {
		for _, alt := range strings.Split(seg, "|") {
			alt = strings.TrimSpace(alt)
			if !strings.HasPrefix(alt, "-") || strings.HasPrefix(alt, "--") {
				continue
			}
			rest := alt[1:]
			if rest == "" {
				continue
			}
			r, size := utf8.DecodeRuneInString(rest)
			if size == len(rest) || rest[size] == ' ' || rest[size] == '=' || rest[size] == '\t' {
				f.Short = string(r)
				break
			}
		}
		if f.Short != "" {
			break
		}
	}

	if strings.HasPrefix(long, "--[no-]") {
		f.Type = "bool"
		long = strings.TrimPrefix(long, "--[no-]")
	} else {
		long = strings.TrimPrefix(long, "--")
	}
	if idx := strings.Index(long, "="); idx >= 0 {
		placeholder := long[idx+1:]
		long = long[:idx]
		if placeholder != "" {
			f.Type = placeholder
		}
		if strings.Contains(placeholder, "...") || strings.Contains(placeholder, ",[") {
			f.Repeatable = true
		}
	}
	f.Name = long
	if f.Name == "" {
		return spellbook.Flag{}, false
	}
	return f, true
}

// defaultRE matches a "; default=\"any\"" or "; default=any" marker.
var defaultRE = regexp.MustCompile(`;\s*default=(?:"([^"]*)"|'([^']*)'|([^,;\s]+))`)

// wideFlagNameRE extracts flag names from a GCLOUD WIDE FLAGS paragraph.
var wideFlagNameRE = regexp.MustCompile(`--[a-z0-9][a-z0-9-]*`)

// namedSummary is one child listed in a GROUPS/COMMANDS section.
type namedSummary struct {
	name    string
	Summary string
}

// parsedArg is one positional argument parsed from the synopsis or the
// POSITIONAL ARGUMENTS section.
type parsedArg struct {
	Name        string
	Description string
	Required    bool
	Variadic    bool
}

// docsExample is one documented usage example.
type docsExample struct {
	Command     string
	Description string
}

// docsDoc is the parsed structure of one cleaned reference page.
type docsDoc struct {
	Summary       string
	Synopsis      string
	Description   []string
	Args          []parsedArg
	Flags         []spellbook.Flag
	GlobalDefs    []spellbook.Flag
	WideFlagNames []string
	Examples      []docsExample
	Children      []namedSummary
}

// isHeading reports whether a text line is a reference section title.
func isHeading(line string) bool {
	if line == "" || line != strings.ToUpper(line) {
		return false
	}
	if strings.HasSuffix(line, " FLAGS") || line == "FLAGS" {
		return true
	}
	switch line {
	case secName, secSynopsis, secDescription, secExamples,
		secPositional, secWideFlags, secGroups, secCommands:
		return true
	}
	return false
}

// splitSections groups rendered lines into titled sections.
func splitSections(text string) []docSection {
	var out []docSection
	var cur *docSection
	for _, line := range strings.Split(text, "\n") {
		if isHeading(line) {
			out = append(out, docSection{Title: line})
			cur = &out[len(out)-1]
			continue
		}
		if cur == nil {
			continue
		}
		cur.Blocks = append(cur.Blocks, docBlock{Kind: "line", Text: line})
	}
	return out
}

// paragraphs merges a section's non-blank lines into paragraph strings.
func paragraphs(blocks []docBlock) []string {
	var out []string
	var cur []string
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.Join(cur, " "))
			cur = nil
		}
	}
	for _, b := range blocks {
		if b.Text == "" {
			flush()
			continue
		}
		cur = append(cur, b.Text)
	}
	flush()
	return out
}

// splitBlocks groups a section's lines into blank-line-separated blocks.
func splitBlocks(blocks []docBlock) [][]string {
	var out [][]string
	var cur []string
	for _, b := range blocks {
		if b.Text == "" {
			if len(cur) > 0 {
				out = append(out, cur)
				cur = nil
			}
			continue
		}
		cur = append(cur, b.Text)
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// parseDocsText parses one cleaned reference page back into structured
// content.
func parseDocsText(text string) *docsDoc {
	doc := &docsDoc{}
	for _, sec := range splitSections(text) {
		switch {
		case sec.Title == secName:
			name := strings.Join(sectionLines(sec), " ")
			doc.Summary = nameAfterDash(name)
		case sec.Title == secSynopsis:
			doc.Synopsis = strings.Join(sectionLines(sec), " ")
		case sec.Title == secDescription:
			doc.Description = paragraphs(sec.Blocks)
		case sec.Title == secExamples:
			doc.Examples = parseExamples(sec.Blocks)
		case sec.Title == secPositional:
			doc.Args = parseArgs(splitBlocks(sec.Blocks))
		case sec.Title == "GLOBAL FLAGS":
			doc.GlobalDefs = append(doc.GlobalDefs, globalDefs(splitBlocks(sec.Blocks))...)
		case isFlagSection(sec.Title):
			doc.Flags = append(doc.Flags, parseFlagDefs(splitBlocks(sec.Blocks))...)
		case sec.Title == secWideFlags:
			doc.WideFlagNames = wideFlagNames(strings.Join(sectionLines(sec), " "))
		case sec.Title == secGroups || sec.Title == secCommands:
			doc.Children = append(doc.Children, parseChildren(splitBlocks(sec.Blocks))...)
		}
	}
	return doc
}

// sectionLines returns the non-blank lines of a section.
func sectionLines(sec docSection) []string {
	var out []string
	for _, b := range sec.Blocks {
		if b.Text != "" {
			out = append(out, b.Text)
		}
	}
	return out
}

// nameAfterDash extracts the summary from a NAME line such as
// "gcloud compute instances list - list Compute Engine instances".
func nameAfterDash(name string) string {
	if idx := strings.Index(name, " - "); idx >= 0 {
		return strings.TrimSpace(name[idx+3:])
	}
	return strings.TrimSpace(name)
}

// wideFlagNames extracts flag names from a wide flags paragraph.
func wideFlagNames(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range wideFlagNameRE.FindAllString(text, -1) {
		n := strings.TrimPrefix(m, "--")
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

// parseFlagDefs parses flag pair blocks from a FLAGS section.
func parseFlagDefs(blocks [][]string) []spellbook.Flag {
	var out []spellbook.Flag
	for _, block := range blocks {
		if len(block) == 0 {
			continue
		}
		f, ok := parseFlagHeader(block[0])
		if !ok {
			continue
		}
		f.Description = strings.Join(block[1:], " ")
		out = append(out, f)
	}
	return out
}

// globalDefs parses the root page's GLOBAL FLAGS definitions with
// Global=true.
func globalDefs(blocks [][]string) []spellbook.Flag {
	var out []spellbook.Flag
	for _, f := range parseFlagDefs(blocks) {
		f.Global = true
		out = append(out, f)
	}
	return out
}

// parseChildren parses GROUPS/COMMANDS pair blocks into child summaries.
func parseChildren(blocks [][]string) []namedSummary {
	var out []namedSummary
	for _, block := range blocks {
		if len(block) == 0 {
			continue
		}
		name := strings.TrimSpace(block[0])
		if !childNameRE.MatchString(name) {
			continue
		}
		out = append(out, namedSummary{
			name:    name,
			Summary: strings.Join(block[1:], " "),
		})
	}
	return out
}

// childNameRE matches single reference child tokens such as "instances",
// "add-access-config", or "bulk".
var childNameRE = regexp.MustCompile(`^[a-z][a-z0-9._-]*$`)

// parseArgs parses POSITIONAL ARGUMENTS pair blocks.
func parseArgs(blocks [][]string) []parsedArg {
	var out []parsedArg
	for _, block := range blocks {
		if len(block) == 0 {
			continue
		}
		a, ok := parseArgHeader(block[0])
		if !ok {
			continue
		}
		a.Description = strings.Join(block[1:], " ")
		out = append(out, a)
	}
	return out
}

// parseArgHeader parses a positional argument header such as "[NAME ...]",
// "[NAME]", or "PROJECT_ID".
func parseArgHeader(header string) (parsedArg, bool) {
	h := strings.TrimSpace(header)
	if h == "" || strings.HasPrefix(h, "--") || strings.HasPrefix(h, "[GCLOUD_WIDE_FLAG") {
		return parsedArg{}, false
	}
	a := parsedArg{}
	inner := h
	if strings.HasPrefix(inner, "[") && strings.HasSuffix(inner, "]") {
		a.Required = false
		inner = strings.TrimSpace(inner[1 : len(inner)-1])
	} else {
		a.Required = true
	}
	if strings.HasPrefix(inner, "(") && strings.HasSuffix(inner, ")") {
		inner = strings.TrimSpace(inner[1 : len(inner)-1])
	}
	if idx := strings.Index(inner, "|"); idx >= 0 {
		inner = strings.TrimSpace(inner[:idx])
	}
	if strings.Contains(inner, "...") {
		a.Variadic = true
		inner = strings.TrimSpace(strings.ReplaceAll(inner, "...", ""))
	}
	inner = strings.TrimSuffix(inner, ",")
	inner = strings.TrimSpace(inner)
	if !argNameRE.MatchString(inner) {
		return parsedArg{}, false
	}
	a.Name = inner
	return a, true
}

// argNameRE matches uppercase placeholder names such as PROJECT_ID or NAME.
var argNameRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// parseExamples pairs EXAMPLES description paragraphs with their command
// pre blocks. A pre block renders as one or more consecutive two-space
// indented lines (a wrapped command) followed by a blank line; consecutive
// indented lines join into one logical command.
func parseExamples(blocks []docBlock) []docsExample {
	var out []docsExample
	desc := ""
	cmd := ""
	flush := func() {
		if cmd != "" {
			out = append(out, docsExample{Command: cmd, Description: desc})
		}
		cmd = ""
	}
	for _, b := range blocks {
		line := b.Text
		switch {
		case line == "":
			// Blank line: ends a pre block.
			flush()
			if cmd == "" {
				desc = ""
			}
		case strings.HasPrefix(line, "  "):
			if cmd == "" {
				cmd = strings.TrimSpace(line)
			} else {
				cmd += " " + strings.TrimSpace(line)
			}
		default:
			flush()
			desc = strings.Join(strings.Fields(desc+" "+strings.TrimSpace(line)), " ")
		}
	}
	flush()
	return out
}
