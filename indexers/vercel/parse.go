package vercel

import (
	"regexp"
	"strings"

	"spell/internal/helpadapter"
	"spell/internal/spellbook"
)

// Canonical section names for parsed help content.
const (
	sectionCommands = "commands"
	sectionOptions  = "options"
	sectionGlobal   = "global-options"
	sectionExamples = "examples"
	sectionArgs     = "arguments"
	sectionIgnore   = "ignore"
)

// knownSections maps exact heading lines to canonical sections. The Vercel
// CLI and its embedded sandbox CLI use two different heading styles.
var knownSections = map[string]string{
	"Commands:":       sectionCommands,
	"Options:":        sectionOptions,
	"Global Options:": sectionGlobal,
	"Examples:":       sectionExamples,
	"Arguments:":      sectionArgs,
	"Notes:":          sectionIgnore,
	"Help:":           sectionIgnore,
	"Documentation:":  sectionIgnore,
	// Sandbox CLI style, with uppercase headings and trailing colons.
	"FLAGS:":        sectionOptions,
	"OPTIONS:":      sectionOptions,
	"AUTH & SCOPE:": sectionOptions,
	"ARGUMENTS:":    sectionArgs,
	"EXAMPLES:":     sectionExamples,
	"GLOBAL FLAGS:": sectionGlobal,
}

// groupedHeadingRe matches Vercel root command-group headings such as
// "Deploy and Develop:" or "Projects and Configuration:".
var groupedHeadingRe = regexp.MustCompile(`^[A-Z][A-Za-z /&+-]*:$`)

// nonGrouped lists headings the grouped regex would otherwise match but whose
// content is not a command listing.
var nonGrouped = map[string]bool{
	"options:":           true,
	"global options:":    true,
	"examples:":          true,
	"arguments:":         true,
	"notes:":             true,
	"flags:":             true,
	"flags and options:": true,
	"help:":              true,
	"documentation:":     true,
	"permissions:":       true,
	"auth & scope:":      true,
	"global flags:":      true,
	"commands:":          true,
}

// parsedHelp holds the sections parsed from one Vercel help text.
type parsedHelp struct {
	usageText   string
	description []string
	pendingDesc string
	argRows     []argRow
	flagRows    []flagRow
	globalRows  []flagRow
	subcommands []listingEntry
	examples    []spellbook.Example
}

// argRow is a raw positional argument before conversion.
type argRow struct {
	name     string
	desc     string
	required bool
	variadic bool
}

// flagRow is a raw option row before conversion.
type flagRow struct {
	name        string
	short       string
	placeholder string
	desc        string
	def         string
	required    bool
}

// listingEntry is one subcommand row before conversion.
type listingEntry struct {
	name string
	desc string
}

// descriptionText returns the flattened description text.
func (p *parsedHelp) descriptionText() string {
	return collapseText(strings.Join(p.description, " "))
}

// usageLines returns the documented usage line, if any.
func (p *parsedHelp) usageLines() []string {
	if p.usageText == "" {
		return nil
	}
	return []string{p.usageText}
}

// args converts raw argument rows, filling gaps from the usage line.
func (p *parsedHelp) args() []spellbook.Arg {
	seen := make(map[string]bool, len(p.argRows))
	args := make([]spellbook.Arg, 0, len(p.argRows))
	for _, r := range p.argRows {
		seen[strings.ToLower(r.name)] = true
		args = append(args, spellbook.Arg{
			Name:        r.name,
			Description: r.desc,
			Required:    r.required,
			Variadic:    r.variadic,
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
// <NUMBER> or <DIR> determine the value type; flags without a placeholder are
// booleans.
func (p *parsedHelp) flags(global bool) []spellbook.Flag {
	flags := make([]spellbook.Flag, 0, len(p.flagRows)+len(p.globalRows))
	appendRow := func(f flagRow) {
		flags = append(flags, spellbook.Flag{
			Name:        f.name,
			Short:       f.short,
			Type:        flagType(f.placeholder),
			Description: f.desc,
			Required:    f.required,
			Default:     f.def,
			Global:      global,
		})
	}
	for _, f := range p.flagRows {
		appendRow(f)
	}
	for _, f := range p.globalRows {
		appendRow(f)
	}
	return flags
}

// flagType maps a placeholder to a value type. Vercel spells standard
// placeholders in capitals and sandbox placeholders in lowercase.
func flagType(placeholder string) string {
	if placeholder == "" {
		return "bool"
	}
	upper := strings.ToUpper(placeholder)
	switch {
	case strings.Contains(upper, "NUMBER"):
		return "number"
	case strings.Contains(upper, "PATH"), strings.Contains(upper, "DIR"), strings.Contains(upper, "FILE"):
		return "path"
	default:
		return "string"
	}
}

// parseHelp splits a sanitized help text into its usage line, description,
// and sections. The sandbox CLI family additionally documents subcommands as
// a bullet list after a "where <subcommand> can be one of:" line.
func parseHelp(text string) parsedHelp {
	var p parsedHelp
	section := ""
	usageSeen := false
	bulletMode := false
	for _, line := range textLines(text) {
		trimmed := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if heading := asHeading(line, trimmed); heading != "" {
			section = heading
			bulletMode = false
			continue
		}
		if trimmed == "" {
			continue
		}
		if section == "" {
			switch {
			case !usageSeen && indent == 0 && strings.HasPrefix(trimmed, "vercel"):
				p.usageText = normalizeBinary(trimmed)
				usageSeen = true
			case indent == 0 && strings.HasPrefix(trimmed, "where <subcommand> can be one of"):
				bulletMode = true
			case bulletMode && indent == 0:
				if e, ok := parseBulletLine(trimmed); ok {
					p.subcommands = append(p.subcommands, e)
				}
			case usageSeen && indent == 0:
				// Description lines sit at column 0 after the usage line.
				p.description = append(p.description, strings.TrimPrefix(trimmed, "> "))
			}
			continue
		}
		switch section {
		case sectionCommands:
			parseListingLines(indent, trimmed, &p)
		case sectionOptions:
			parseFlagLines(indent, trimmed, &p.flagRows)
		case sectionGlobal:
			parseFlagLines(indent, trimmed, &p.globalRows)
		case sectionArgs:
			parseArgumentLines(trimmed, &p)
		case sectionExamples:
			parseExampleLine(indent, trimmed, &p)
		}
	}
	return p
}

func textLines(text string) []string {
	return strings.Split(text, "\n")
}

// asHeading returns the canonical section for an unindented heading line, or
// an empty string when the line is not a heading.
func asHeading(line, trimmed string) string {
	if trimmed == "" || line != trimmed {
		return ""
	}
	if s, ok := knownSections[trimmed]; ok {
		return s
	}
	if groupedHeadingRe.MatchString(trimmed) && !nonGrouped[strings.ToLower(trimmed)] {
		return sectionCommands
	}
	return ""
}

// normalizeBinary rewrites platform-specific binary names to "vercel".
func normalizeBinary(s string) string {
	return strings.ReplaceAll(s, "vc.exe", "vercel")
}

var bulletLineRe = regexp.MustCompile(`^- ([a-z0-9][a-z0-9-]*) - (.*)$`)
var aliasTailRe = regexp.MustCompile(`\s*\[alias(?:es)?: [^\]]*\]$`)

// parseBulletLine parses a sandbox bullet row such as
// "- list - List all sandboxes for the specified account and project. [alias: ls]".
func parseBulletLine(trimmed string) (listingEntry, bool) {
	m := bulletLineRe.FindStringSubmatch(trimmed)
	if m == nil {
		return listingEntry{}, false
	}
	return listingEntry{
		name: m[1],
		desc: aliasTailRe.ReplaceAllString(collapseText(m[2]), ""),
	}, true
}

var listingRowRe = regexp.MustCompile(`^([a-z0-9][a-z0-9._-]*)(?:\s+(<[^>]+>|\[[^\]]+\]\.?)?)?(?:\.{0,3})?(?:\s{2,}(.*))?$`)

// parseListingLines folds one Commands section line into pending rows. Rows
// sit at indent 2 and may carry an argument suffix such as "put <pathToFile>";
// deeper lines continue the previous description.
func parseListingLines(indent int, trimmed string, p *parsedHelp) {
	if indent < 2 {
		return
	}
	if indent == 2 {
		m := listingRowRe.FindStringSubmatch(trimmed)
		if m != nil && m[1] != "" {
			desc := ""
			if m[3] != "" {
				desc = aliasTailRe.ReplaceAllString(collapseText(m[3]), "")
			}
			p.subcommands = append(p.subcommands, listingEntry{name: m[1], desc: desc})
			return
		}
	}
	if n := len(p.subcommands); n > 0 {
		p.subcommands[n-1].desc = joinDesc(p.subcommands[n-1].desc, trimmed)
	}
}

var flagRowRe = regexp.MustCompile(`^(?:-(\w),\s+)?(--[A-Za-z0-9][\w.-]*)(?:,\s*-(\w))?(?:\s+(<[^>]+>))?(?:\s+-\s+|\s{2,})(.*)$`)

// parseFlagLines folds one Options section line into pending rows. Vercel
// spells options compactly ("-a, --all  Show all team events") while the
// embedded sandbox CLI spells them with a dash separator
// ("--all, -a  - Show all sandboxes. [optional]").
func parseFlagLines(indent int, trimmed string, rows *[]flagRow) {
	m := flagRowRe.FindStringSubmatch(trimmed)
	if m == nil || m[2] == "" {
		if n := len(*rows); n > 0 && indent > 2 {
			row := &(*rows)[n-1]
			row.desc = joinDesc(row.desc, trimmed)
		}
		return
	}
	short := m[1]
	if short == "" {
		short = m[3]
	}
	row := flagRow{
		name:        strings.TrimPrefix(m[2], "--"),
		short:       short,
		placeholder: strings.TrimSuffix(strings.TrimPrefix(m[4], "<"), ">"),
		desc:        collapseText(m[5]),
	}
	row.desc = stripOptionMarkers(row.desc, &row.required, &row.def)
	*rows = append(*rows, row)
}

var optionMarkerRe = regexp.MustCompile(`\s*\[(optional|required)\]$`)
var defaultRe = regexp.MustCompile(`\(default: ([^)\s,]+)\)$`)

// stripOptionMarkers removes trailing "[optional]" and "[required]" markers
// and extracts a trailing "(default: X)" fragment when the value is a single
// simple token.
func stripOptionMarkers(desc string, required *bool, def *string) string {
	for {
		loc := optionMarkerRe.FindStringSubmatchIndex(desc)
		if loc == nil {
			break
		}
		if desc[loc[2]:loc[3]] == "required" {
			*required = true
		}
		desc = strings.TrimSpace(desc[:loc[0]])
	}
	if loc := defaultRe.FindStringSubmatchIndex(desc); loc != nil {
		*def = desc[loc[2]:loc[3]]
		desc = strings.TrimSpace(desc[:loc[0]])
	}
	return desc
}

var sandboxArgRe = regexp.MustCompile(`^(<[^>]+>|\[[^\]]+\])(\.\.\.)?(?:\s+-\s+|\s{2,})(.*)$`)

// parseArgumentLines folds one ARGUMENTS section line into pending rows. The
// sandbox CLI spells arguments as "<name> - description".
func parseArgumentLines(trimmed string, p *parsedHelp) {
	m := sandboxArgRe.FindStringSubmatch(trimmed)
	if m == nil {
		if n := len(p.argRows); n > 0 {
			p.argRows[n-1].desc = joinDesc(p.argRows[n-1].desc, trimmed)
		}
		return
	}
	inner := strings.TrimPrefix(m[1], "<")
	inner = strings.TrimSuffix(inner, ">")
	inner = strings.TrimSuffix(strings.TrimPrefix(inner, "["), "]")
	p.argRows = append(p.argRows, argRow{
		name:     inner,
		desc:     collapseText(m[3]),
		required: strings.HasPrefix(m[1], "<"),
		variadic: m[2] != "",
	})
}

// usageArgRe matches bracketed or angle-bracketed usage tokens, optionally
// followed by an ellipsis for variadic arguments.
var usageArgRe = regexp.MustCompile(`\[[^\]]*\]\.{0,3}|<[^>]*>\.{0,3}`)

// usagePositionals extracts positional arguments documented on the usage line
// while skipping option and subcommand markers. Multi-word tokens such as
// "[command | path]" keep their raw inner text as the name.
func usagePositionals(usage string) []argRow {
	var rows []argRow
	for _, m := range usageArgRe.FindAllString(usage, -1) {
		variadic := strings.HasSuffix(m, "...")
		inner := strings.TrimSuffix(m, "...")
		name := strings.TrimSuffix(strings.TrimPrefix(inner, "["), "]")
		name = strings.TrimSuffix(strings.TrimPrefix(name, "<"), ">")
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

// parseExampleLine folds one Examples section line into pending examples.
// Description lines precede their command lines; consecutive commands share
// the description, which attaches to the first command of the group.
func parseExampleLine(indent int, trimmed string, p *parsedHelp) {
	command := ""
	switch {
	case strings.HasPrefix(trimmed, "$ "):
		command = normalizeBinary(strings.TrimSpace(strings.TrimPrefix(trimmed, "$ ")))
	case trimmed == "vercel" || strings.HasPrefix(trimmed, "vercel "):
		command = normalizeBinary(trimmed)
	}
	if command == "" {
		// A description line: hold it for the next command line.
		p.pendingDesc = joinDesc(p.pendingDesc, trimmed)
		return
	}
	description := p.pendingDesc
	p.pendingDesc = ""
	p.examples = append(p.examples, spellbook.Example{Command: command, Description: description})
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

// joinDesc appends text to a description with a single space.
func joinDesc(desc, text string) string {
	if desc == "" {
		return collapseText(text)
	}
	return desc + " " + collapseText(text)
}

// collapseText normalizes runs of whitespace to single spaces.
func collapseText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
