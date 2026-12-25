package netlify

import (
	"regexp"
	"strings"

	"spell/internal/helpadapter"
	"spell/internal/spellbook"
)

// sectionHeadings lists the uppercase section headings the Netlify CLI help
// uses. Content lines are indented below each heading.
var sectionHeadings = []string{
	"VERSION",
	"USAGE",
	"OPTIONS",
	"ARGUMENTS",
	"EXAMPLES",
	"DESCRIPTION",
	"COMMANDS",
	"ALIASES",
}

// parsedHelp holds the sections parsed from one Netlify help text.
type parsedHelp struct {
	banner      string
	description []string
	usageText   string
	argRows     []argRow
	flagRows    []flagRow
	subcommands []listingEntry
	examples    []spellbook.Example
}

// argRow is a raw ARGUMENTS row before conversion.
type argRow struct {
	name     string
	desc     string
	required bool
	variadic bool
}

// flagRow is a raw OPTIONS row before conversion.
type flagRow struct {
	name        string
	short       string
	placeholder string
	desc        string
	def         string
}

// listingEntry is one COMMANDS row before conversion.
type listingEntry struct {
	name string
	desc string
}

// descriptionText returns the flattened DESCRIPTION section text.
func (p *parsedHelp) descriptionText() string {
	return collapseLines(p.description)
}

// explanationText returns the banner and description text.
func (p *parsedHelp) explanationText() string {
	text := p.descriptionText()
	if text == "" {
		text = collapseLines([]string{p.banner})
	}
	return text
}

// usageLines returns the documented usage line, if any.
func (p *parsedHelp) usageLines() []string {
	if p.usageText == "" {
		return nil
	}
	return []string{p.usageText}
}

// args converts raw argument rows, filling gaps from the usage line when the
// ARGUMENTS section omits a positional argument. Requiredness and variadic
// markers come from the usage line's <name> and [name...] tokens.
func (p *parsedHelp) args() []spellbook.Arg {
	usage := make(map[string]argRow)
	for _, u := range usagePositionals(p.usageText) {
		usage[strings.ToLower(u.name)] = u
	}
	seen := make(map[string]bool, len(p.argRows))
	args := make([]spellbook.Arg, 0, len(p.argRows))
	for _, r := range p.argRows {
		required, variadic := r.required, r.variadic
		if u, ok := usage[strings.ToLower(r.name)]; ok {
			required = required || u.required
			variadic = variadic || u.variadic
		}
		seen[strings.ToLower(r.name)] = true
		args = append(args, spellbook.Arg{
			Name:        r.name,
			Description: r.desc,
			Required:    required,
			Variadic:    variadic,
		})
	}
	for _, u := range usagePositionals(p.usageText) {
		if seen[strings.ToLower(u.name)] {
			continue
		}
		seen[strings.ToLower(u.name)] = true
		args = append(args, spellbook.Arg{
			Name:     u.name,
			Required: u.required,
			Variadic: u.variadic,
		})
	}
	return args
}

// flags converts raw option rows into spellbook flags. Placeholders such as
// <path> or <number> determine the value type.
func (p *parsedHelp) flags() []spellbook.Flag {
	flags := make([]spellbook.Flag, 0, len(p.flagRows))
	for _, f := range p.flagRows {
		flags = append(flags, spellbook.Flag{
			Name:        f.name,
			Short:       f.short,
			Type:        flagType(f.placeholder),
			Description: f.desc,
			Default:     f.def,
		})
	}
	return flags
}

// flagType maps a placeholder such as <path> or <number> to a value type.
// Flags without a placeholder are booleans.
func flagType(placeholder string) string {
	if placeholder == "" {
		return "bool"
	}
	lower := strings.ToLower(placeholder)
	switch {
	case strings.Contains(lower, "number"), strings.Contains(lower, "integer"), strings.Contains(lower, "int"):
		return "number"
	case lower == "path", lower == "dir", lower == "folder", lower == "directory", lower == "file":
		return "path"
	default:
		return "string"
	}
}

// parseHelp splits a sanitized help text into its banner, description, and
// uppercase sections.
func parseHelp(text string) parsedHelp {
	var p parsedHelp
	lines := strings.Split(text, "\n")
	section := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if heading := asHeading(line, trimmed); heading != "" {
			section = heading
			continue
		}
		if trimmed == "" {
			continue
		}
		if section == "" {
			if line == trimmed {
				// Unindented lines before the first heading form the banner
				// or description.
				p.banner = trimmed
				p.description = append(p.description, trimmed)
			}
			continue
		}
		if line == trimmed {
			// Unindented trailing lines, such as documentation links, are
			// not part of the section content.
			continue
		}
		switch section {
		case "USAGE":
			p.usageText = parseUsageLine(trimmed)
		case "OPTIONS":
			parseOptionLines(line, &p)
		case "ARGUMENTS":
			parseArgumentLines(line, &p)
		case "COMMANDS":
			if e, ok := parseListingLine(line); ok {
				p.subcommands = append(p.subcommands, e)
			} else if n := len(p.subcommands); n > 0 {
				// A deeper line continues the previous listing description.
				p.subcommands[n-1].desc = joinDesc(p.subcommands[n-1].desc, trimmed)
			}
		case "EXAMPLES":
			parseExampleLine(trimmed, &p)
		case "DESCRIPTION":
			p.description = append(p.description, trimmed)
		}
	}
	return p
}

// asHeading returns the section heading for an unindented heading line, or an
// empty string when the line is not a heading.
func asHeading(line, trimmed string) string {
	if trimmed == "" || line != trimmed {
		return ""
	}
	for _, h := range sectionHeadings {
		if trimmed == h {
			return h
		}
	}
	return ""
}

var usagePrefixRe = regexp.MustCompile(`^\$\s*`)

// parseUsageLine strips the "$ " prompt prefix from a USAGE row.
func parseUsageLine(trimmed string) string {
	return strings.TrimSpace(usagePrefixRe.ReplaceAllString(trimmed, ""))
}

var optionLineRe = regexp.MustCompile(`^(?:-(\w),\s+)?(--[A-Za-z0-9][\w.-]*)(?:\s+(<[^>]+>))?(?:\s{2,}(.*))?$`)

// parseOptionLines folds one OPTIONS section line into pending rows.
// Wrapped description lines continue the previous row. A line that names a
// flag without a placeholder or description is a wrapped continuation, such
// as the "--request" fragment at the end of a wrapped sentence.
func parseOptionLines(line string, p *parsedHelp) {
	trimmed := strings.TrimSpace(line)
	m := optionLineRe.FindStringSubmatch(trimmed)
	if m == nil || m[2] == "" || (m[3] == "" && m[4] == "") {
		if n := len(p.flagRows); n > 0 {
			p.flagRows[n-1].desc = joinDesc(p.flagRows[n-1].desc, trimmed)
		}
		return
	}
	row := flagRow{
		name:        strings.TrimPrefix(m[2], "--"),
		short:       m[1],
		placeholder: strings.TrimSuffix(strings.TrimPrefix(m[3], "<"), ">"),
		desc:        collapseText(m[4]),
	}
	row.desc = stripDefault(row.desc, &row.def)
	p.flagRows = append(p.flagRows, row)
}

var argumentLineRe = regexp.MustCompile(`^(\S+)\s{2,}(.*\S)?$`)

// parseArgumentLines folds one ARGUMENTS section line into pending rows.
// Wrapped description lines continue the previous row.
func parseArgumentLines(line string, p *parsedHelp) {
	trimmed := strings.TrimSpace(line)
	m := argumentLineRe.FindStringSubmatch(trimmed)
	if m == nil || m[1] == "" {
		if n := len(p.argRows); n > 0 {
			p.argRows[n-1].desc = joinDesc(p.argRows[n-1].desc, trimmed)
		}
		return
	}
	name := m[1]
	variadic := strings.HasSuffix(name, "...")
	name = strings.TrimSuffix(name, "...")
	p.argRows = append(p.argRows, argRow{
		name:     name,
		desc:     collapseText(m[2]),
		variadic: variadic,
	})
}

// usagePositionals extracts positional arguments documented on the usage line
// while skipping option and subcommand markers.
func usagePositionals(usage string) []argRow {
	var rows []argRow
	for _, f := range strings.Fields(usage) {
		variadic := strings.HasSuffix(f, "...")
		inner := strings.TrimSuffix(f, "...")
		if !strings.ContainsAny(inner, "[]<>") {
			continue
		}
		name := strings.Trim(inner, "[]<>")
		switch strings.ToLower(name) {
		case "", "options", "command", "flags":
			continue
		}
		rows = append(rows, argRow{
			name:     name,
			required: strings.HasPrefix(inner, "<"),
			variadic: variadic,
		})
	}
	return rows
}

var commandLineRe = regexp.MustCompile(`^\$\s+(.+?)\s{2,}(.*)$`)

// parseListingLine parses one COMMANDS row such as
// "$ env:clone        Clone environment variables from one project to
// another". Names repeat the full command path, either colon style
// ("env:clone") or space style ("database migrations apply").
func parseListingLine(line string) (listingEntry, bool) {
	trimmed := strings.TrimSpace(line)
	m := commandLineRe.FindStringSubmatch(trimmed)
	if m == nil {
		return listingEntry{}, false
	}
	name := strings.TrimSpace(m[1])
	for _, tok := range strings.Fields(name) {
		if !isNameToken(tok) {
			return listingEntry{}, false
		}
	}
	return listingEntry{name: name, desc: collapseText(m[2])}, true
}

// isNameToken reports whether a token looks like a command name fragment.
func isNameToken(tok string) bool {
	if tok == "" {
		return false
	}
	for _, r := range tok {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == ':':
		default:
			return false
		}
	}
	return true
}

// collectListings records the descriptions a parent help text documents for
// its subcommands. The map is keyed by the child's full space-joined path.
func collectListings(key, text string, listings map[string]string) {
	p := parseHelp(helpadapter.SanitizeHelp(text))
	parentTokens := []string{}
	if key != "" {
		parentTokens = strings.Fields(key)
	}
	for _, sc := range p.subcommands {
		tokens := strings.FieldsFunc(sc.name, func(r rune) bool {
			return r == ' ' || r == ':'
		})
		// Listings repeat the full parent path prefix; accept only names
		// that extend it, since leaf commands echo their siblings instead.
		if len(tokens) <= len(parentTokens) {
			continue
		}
		match := true
		for i, tok := range parentTokens {
			if tokens[i] != tok {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		tokens = tokens[len(parentTokens):]
		child := strings.Join(tokens, " ")
		if key != "" {
			child = key + " " + child
		}
		if listings[child] == "" {
			listings[child] = sc.desc
		}
	}
}

// parseExampleLine folds one EXAMPLES row into an example. Inline comments
// after " #" become the example description.
func parseExampleLine(trimmed string, p *parsedHelp) {
	if !strings.HasPrefix(trimmed, "$") {
		return
	}
	command := strings.TrimSpace(strings.TrimPrefix(trimmed, "$"))
	if command == "" {
		return
	}
	description := ""
	if idx := strings.Index(command, " # "); idx >= 0 {
		description = collapseText(command[idx+len(" # "):])
		command = strings.TrimSpace(command[:idx])
	}
	p.examples = append(p.examples, spellbook.Example{Command: command, Description: description})
}

var defaultRe = regexp.MustCompile(`\(default: ([^)\s,]+)\)$`)

// stripDefault extracts a trailing "(default: X)" fragment into def when the
// value is a single simple token. Surrounding quotes are removed.
func stripDefault(desc string, def *string) string {
	loc := defaultRe.FindStringSubmatchIndex(desc)
	if loc == nil {
		return desc
	}
	value := desc[loc[2]:loc[3]]
	*def = strings.Trim(value, "\"")
	return strings.TrimSpace(desc[:loc[0]])
}

// joinDesc appends text to a description with a single space.
func joinDesc(desc, text string) string {
	if desc == "" {
		return collapseText(text)
	}
	return desc + " " + collapseText(text)
}

// collapseLines flattens section lines into single-spaced text.
func collapseLines(lines []string) string {
	return strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
}

// collapseText normalizes runs of whitespace in a single string.
func collapseText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
