package supabase

import (
	"regexp"
	"strings"

	"spell/internal/helpadapter"
	"spell/internal/spellbook"
)

// sectionHeadings lists the top-level section headings the Supabase CLI help
// uses. Content lines are indented below each heading.
var sectionHeadings = []string{
	"DESCRIPTION",
	"TARGET",
	"USAGE",
	"ARGUMENTS",
	"SUBCOMMANDS",
	"FLAGS",
	"GLOBAL FLAGS",
	"EXAMPLES",
	"PERMISSIONS",
}

// parsedHelp holds the sections parsed from one Supabase help text.
type parsedHelp struct {
	description    []string
	target         []string
	usage          []string
	argLines       []argLine
	flagLines      []flagLine
	globalLines    []flagLine
	subcommands    []listingEntry
	examples       []spellbook.Example
	pendingComment string
}

// argLine is a raw ARGUMENTS row before conversion.
type argLine struct {
	name     string
	typ      string
	desc     string
	variadic bool
	optional bool
}

// flagLine is a raw FLAGS or GLOBAL FLAGS row before conversion.
type flagLine struct {
	name       string
	short      string
	typ        string
	desc       string
	def        string
	takesValue bool
}

// listingEntry is one SUBCOMMANDS row.
type listingEntry struct {
	name string
	desc string
}

// descriptionText returns the flattened DESCRIPTION section text.
func (p *parsedHelp) descriptionText() string {
	return collapse(p.description)
}

// targetText returns the flattened TARGET section text.
func (p *parsedHelp) targetText() string {
	return collapse(p.target)
}

// args converts parsed ARGUMENTS rows into spellbook arguments. Rows ending
// with "(optional)" are optional; the rest are required.
func (p *parsedHelp) args() []spellbook.Arg {
	args := make([]spellbook.Arg, 0, len(p.argLines))
	for _, a := range p.argLines {
		args = append(args, spellbook.Arg{
			Name:        a.name,
			Type:        a.typ,
			Description: a.desc,
			Required:    !a.optional,
			Variadic:    a.variadic,
		})
	}
	return args
}

// flags converts parsed flag rows into spellbook flags. GLOBAL FLAGS rows are
// marked global. Flags that accept no value are booleans.
func (p *parsedHelp) flags() []spellbook.Flag {
	flags := make([]spellbook.Flag, 0, len(p.flagLines)+len(p.globalLines))
	seen := make(map[string]bool)
	appendFlag := func(f flagLine, global bool) {
		if f.name == "" || seen[f.name] {
			return
		}
		seen[f.name] = true
		typ := f.typ
		if typ == "" {
			if f.takesValue {
				typ = "string"
			} else {
				typ = "bool"
			}
		}
		flags = append(flags, spellbook.Flag{
			Name:        f.name,
			Short:       f.short,
			Type:        typ,
			Description: f.desc,
			Default:     f.def,
			Global:      global,
		})
	}
	for _, f := range p.flagLines {
		appendFlag(f, false)
	}
	for _, f := range p.globalLines {
		appendFlag(f, true)
	}
	return flags
}

// parseHelp splits a sanitized help text into sections and parses each one.
func parseHelp(text string) parsedHelp {
	var p parsedHelp
	section := ""
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if heading := asHeading(line, trimmed); heading != "" {
			section = heading
			continue
		}
		if section == "" || trimmed == "" {
			continue
		}
		switch section {
		case "DESCRIPTION":
			p.description = append(p.description, trimmed)
		case "TARGET":
			p.target = append(p.target, trimmed)
		case "USAGE":
			// Normalize runs of spaces so usage lines stay single-spaced.
			p.usage = append(p.usage, collapseSpaces(trimmed))
		case "ARGUMENTS":
			if a, ok := parseArgLine(line); ok {
				p.argLines = append(p.argLines, a)
			}
		case "SUBCOMMANDS":
			if e, ok := parseListingLine(line); ok {
				p.subcommands = append(p.subcommands, e)
			}
		case "FLAGS":
			if f, ok := parseFlagLine(line); ok {
				p.flagLines = append(p.flagLines, f)
			}
		case "GLOBAL FLAGS":
			if f, ok := parseFlagLine(line); ok {
				p.globalLines = append(p.globalLines, f)
			}
		case "EXAMPLES":
			p.parseExampleLine(trimmed)
		}
	}
	return p
}

// asHeading returns the section heading for an unindented heading line, or an
// empty string when the line is not a heading.
func asHeading(line, trimmed string) string {
	if trimmed == "" || line != trimmed {
		// Section headings are unindented; content lines are indented.
		return ""
	}
	for _, h := range sectionHeadings {
		if trimmed == h {
			return h
		}
	}
	return ""
}

// collectListings records the descriptions a parent help text documents for
// its subcommands. The map is keyed by the child's full space-joined path.
func collectListings(key, text string, listings map[string]string) {
	p := parseHelp(helpadapter.SanitizeHelp(text))
	for _, sc := range p.subcommands {
		child := sc.name
		if key != "" {
			child = key + " " + sc.name
		}
		if listings[child] == "" {
			listings[child] = sc.desc
		}
	}
}

var argLineRe = regexp.MustCompile(`^(.+?)\s+([a-z]+)\s{2,}(.*)$`)
var optionalArgRe = regexp.MustCompile(`\s*\(optional\)$`)

// parseArgLine parses one ARGUMENTS row such as
// "Function name... string  Names of Functions to deploy. (optional)".
func parseArgLine(line string) (argLine, bool) {
	trimmed := strings.TrimSpace(line)
	m := argLineRe.FindStringSubmatch(trimmed)
	if m == nil {
		return argLine{}, false
	}
	typ := m[2]
	if !isTypeWord(typ) {
		return argLine{}, false
	}
	namePart := strings.TrimSpace(m[1])
	variadic := strings.HasSuffix(namePart, "...")
	name := strings.TrimSuffix(namePart, "...")
	desc := strings.TrimSpace(m[3])
	optional := false
	if loc := optionalArgRe.FindStringIndex(desc); loc != nil {
		optional = true
		desc = strings.TrimSpace(desc[:loc[0]])
	}
	return argLine{
		name:     name,
		typ:      typ,
		desc:     collapseSpaces(desc),
		variadic: variadic,
		optional: optional,
	}, true
}

// typeWords is the set of bare type words Supabase uses after flag names.
var typeWords = map[string]bool{
	"string":  true,
	"integer": true,
	"choice":  true,
	"number":  true,
	"boolean": true,
	"bool":    true,
	"float":   true,
}

func isTypeWord(word string) bool {
	return typeWords[word]
}

var listingLineRe = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9,_-]*)\s{2,}(.*)$`)

// parseListingLine parses one SUBCOMMANDS row such as
// "list       Lists available physical backups  [remote only]" or
// "migration, migrations Manage database migration scripts". The first name
// before a comma is the primary command name; alias names are ignored so the
// spellbook keeps one entry per command.
func parseListingLine(line string) (listingEntry, bool) {
	trimmed := strings.TrimLeft(line, " ")
	m := listingLineRe.FindStringSubmatch(trimmed)
	if m == nil {
		return listingEntry{}, false
	}
	names := strings.Split(m[1], ",")
	name := strings.TrimSpace(names[0])
	if name == "" {
		return listingEntry{}, false
	}
	return listingEntry{
		name: name,
		desc: collapseSpaces(m[2]),
	}, true
}

// flagRowRe splits a flag row into the flag tokens and the description that
// follows two or more spaces.
var flagRowRe = regexp.MustCompile(`^--([A-Za-z0-9][\w.-]*)(\[=[^\]]*\])?(?:,\s*-(\w))?(\s+(<[^\s>]+>|\S+))?\s{2,}(.*)$`)

var typeWordRe = regexp.MustCompile(`^[a-z]+$`)
var placeholderRe = regexp.MustCompile(`^<[^>]+>$`)
var defaultRe = regexp.MustCompile(`\(default: ([^)\s,]+)\)$`)

// parseFlagLine parses one FLAGS or GLOBAL FLAGS row. Rows spell the long
// name first, then an optional short alias, then an optional bare type word
// or placeholder, then the description.
func parseFlagLine(line string) (flagLine, bool) {
	trimmed := strings.TrimLeft(line, " ")
	if !strings.HasPrefix(trimmed, "--") {
		return flagLine{}, false
	}
	m := flagRowRe.FindStringSubmatch(trimmed)
	if m == nil {
		return flagLine{}, false
	}
	f := flagLine{name: m[1], short: m[3], desc: collapseSpaces(m[6])}
	if m[2] != "" {
		// Optional value marker such as "[=<ref|branch>]": the flag works
		// bare but also accepts a value.
		f.takesValue = true
	}
	value := m[5]
	switch {
	case placeholderRe.MatchString(value):
		// A placeholder such as "<bash|zsh|fish|sh>" lists alternatives.
		if strings.Contains(value, "|") {
			f.typ = "choice"
		} else {
			f.typ = "string"
		}
		f.takesValue = true
	case typeWordRe.MatchString(value) && isTypeWord(value):
		f.typ = value
		f.takesValue = true
	}
	if loc := defaultRe.FindStringSubmatchIndex(f.desc); loc != nil {
		f.def = f.desc[loc[2]:loc[3]]
		f.desc = collapseSpaces(strings.TrimSpace(f.desc[:loc[0]]))
	}
	return f, true
}

// parseExampleLine folds one EXAMPLES row into pending examples. Comment
// lines document the command that follows them.
func (p *parsedHelp) parseExampleLine(trimmed string) {
	switch {
	case strings.HasPrefix(trimmed, "#"):
		p.pendingComment = collapseSpaces(strings.TrimPrefix(trimmed, "#"))
	case strings.HasPrefix(trimmed, "supabase"):
		p.examples = append(p.examples, spellbook.Example{
			Command:     trimmed,
			Description: p.pendingComment,
		})
		p.pendingComment = ""
	}
}

// collapseSpaces normalizes runs of whitespace to single spaces.
func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
