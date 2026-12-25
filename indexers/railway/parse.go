package railway

import (
	"regexp"
	"strings"

	"spell/internal/helpadapter"
	"spell/internal/spellbook"
)

// sectionHeadings lists the subcommand-section headings Railway help uses.
// "Usage:" is handled separately because the usage text sits on the same line.
var sectionHeadings = []string{"Commands:", "Arguments:", "Options:", "Examples:"}

// parsedHelp holds the sections parsed from one Railway help text.
type parsedHelp struct {
	description []string
	usageText   string
	argRows     []argRow
	flagRows    []flagRow
	subcommands []listingEntry
	examples    []spellbook.Example
}

// argRow is a raw Arguments row before conversion.
type argRow struct {
	name     string
	desc     string
	required bool
	variadic bool
}

// flagRow is a raw Options row before conversion.
type flagRow struct {
	name        string
	short       string
	placeholder string
	desc        string
	def         string
}

// listingEntry is one Commands row.
type listingEntry struct {
	name string
	desc string
}

// descriptionText returns the flattened first paragraph of the description.
func (p *parsedHelp) descriptionText() string {
	if len(p.description) == 0 {
		return ""
	}
	return collapseSpaces(p.description[0])
}

// explanationText returns all description paragraphs joined with newlines.
func (p *parsedHelp) explanationText() string {
	out := make([]string, 0, len(p.description))
	for _, para := range p.description {
		out = append(out, collapseSpaces(para))
	}
	return strings.Join(out, "\n")
}

// usageLines returns the documented usage line, if any.
func (p *parsedHelp) usageLines() []string {
	if p.usageText == "" {
		return nil
	}
	return []string{p.usageText}
}

// args converts raw argument rows, filling gaps from the usage line when the
// Arguments section omits a positional argument.
func (p *parsedHelp) args() []spellbook.Arg {
	args := make([]spellbook.Arg, 0, len(p.argRows))
	for _, r := range p.argRows {
		args = append(args, spellbook.Arg{
			Name:        r.name,
			Description: r.desc,
			Required:    r.required,
			Variadic:    r.variadic,
		})
	}
	return args
}

// flags converts raw option rows into spellbook flags. Placeholders determine
// the value type; flags without a placeholder are booleans.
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

// flagType maps a placeholder such as <PROJECT> or [<SERVICE>] to a value
// type. Flags without a placeholder are booleans.
func flagType(placeholder string) string {
	switch {
	case placeholder == "":
		return "bool"
	case strings.Contains(strings.ToUpper(placeholder), "PATH"):
		return "path"
	case strings.Contains(strings.ToUpper(placeholder), "NUMBER"):
		return "number"
	default:
		return "string"
	}
}

// parseHelp splits a sanitized help text into its description, usage line,
// and sections.
func parseHelp(text string) parsedHelp {
	var p parsedHelp
	lines := strings.Split(text, "\n")
	section := ""
	usageSeen := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if heading := asHeading(line, trimmed); heading != "" {
			section = heading
			continue
		}
		if trimmed == "" {
			continue
		}
		if section == "" && line == trimmed {
			if !usageSeen && strings.HasPrefix(trimmed, "Usage:") {
				p.usageText = normalizeBinary(strings.TrimSpace(strings.TrimPrefix(trimmed, "Usage:")))
				usageSeen = true
			} else if !usageSeen {
				// Description paragraphs precede the usage line.
				p.description = append(p.description, trimmed)
			}
			continue
		}
		if indent == 0 {
			// Trailing notes and unrelated unindented lines are ignored.
			continue
		}
		switch section {
		case "Commands:":
			if e, ok := parseListingLine(indent, line); ok {
				p.subcommands = append(p.subcommands, e)
			}
		case "Arguments:":
			parseArgumentLines(indent, line, &p)
		case "Options:":
			parseOptionLines(indent, line, &p)
		case "Examples:":
			if trimmed == "railway" || strings.HasPrefix(trimmed, "railway ") {
				p.examples = append(p.examples, spellbook.Example{Command: trimmed})
			}
		}
	}
	p.mergeUsagePositionals()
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

// normalizeBinary rewrites platform-specific binary names to "railway".
func normalizeBinary(s string) string {
	return strings.ReplaceAll(s, "railway.exe", "railway")
}

var listingLineRe = regexp.MustCompile(`^([a-z0-9][a-z0-9_-]*)(?:\s{2,}(.*))?$`)
var aliasesRe = regexp.MustCompile(`\s*\[alias(?:es)?: [^\]]*\]$`)

// parseListingLine parses one Commands row such as
// "delete            Delete a project [aliases: rm, remove]". Rows sit at
// indent 2; deeper lines continue the previous description.
func parseListingLine(indent int, line string) (listingEntry, bool) {
	if indent != 2 {
		return listingEntry{}, false
	}
	trimmed := strings.TrimSpace(line)
	m := listingLineRe.FindStringSubmatch(trimmed)
	if m == nil || m[1] == "" {
		return listingEntry{}, false
	}
	desc := ""
	if m[2] != "" {
		desc = aliasesRe.ReplaceAllString(collapseSpaces(m[2]), "")
	}
	return listingEntry{name: m[1], desc: desc}, true
}

// parseArgumentLines folds one Arguments section line into pending rows.
// Rows may be compact ("[ENVIRONMENT]  The environment to link to") or
// next-line ("[QUERY]" with the description on deeper lines).
func parseArgumentLines(indent int, line string, p *parsedHelp) {
	trimmed := strings.TrimSpace(line)
	name, desc, required, variadic, ok := parseArgToken(trimmed)
	if !ok {
		// A deeper line continues the description of the previous row.
		if n := len(p.argRows); n > 0 {
			p.argRows[n-1].desc = joinDesc(p.argRows[n-1].desc, trimmed)
		}
		return
	}
	p.argRows = append(p.argRows, argRow{
		name:     name,
		desc:     collapseSpaces(desc),
		required: required,
		variadic: variadic,
	})
}

// parseArgToken parses an argument token such as "[ENVIRONMENT]",
// "<QUERY>...", or "[REGION=REPLICAS]..." with an optional inline description.
func parseArgToken(trimmed string) (name, desc string, required, variadic, ok bool) {
	if trimmed == "" {
		return "", "", false, false, false
	}
	var token, rest string
	switch {
	case strings.HasPrefix(trimmed, "["):
		end := strings.LastIndexByte(trimmed, ']')
		if end < 0 {
			return "", "", false, false, false
		}
		token = strings.TrimSpace(trimmed[1:end])
		rest = trimmed[end+1:]
	case strings.HasPrefix(trimmed, "<"):
		end := strings.IndexByte(trimmed, '>')
		if end < 0 {
			return "", "", false, false, false
		}
		token = strings.TrimSpace(trimmed[1:end])
		rest = trimmed[end+1:]
	default:
		return "", "", false, false, false
	}
	if token == "" || strings.ContainsAny(token, " \t") {
		return "", "", false, false, false
	}
	required = strings.HasPrefix(trimmed, "<")
	if strings.HasPrefix(rest, "...") {
		variadic = true
		rest = rest[len("..."):]
	}
	if strings.TrimSpace(rest) != "" {
		desc = strings.TrimSpace(rest)
	}
	return token, desc, required, variadic, true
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

// mergeUsagePositionals appends positional arguments documented only on the
// usage line, so commands whose help omits an Arguments section still expose
// their positionals.
func (p *parsedHelp) mergeUsagePositionals() {
	seen := make(map[string]bool, len(p.argRows))
	for _, r := range p.argRows {
		seen[strings.ToLower(r.name)] = true
	}
	for _, u := range usagePositionals(p.usageText) {
		if seen[strings.ToLower(u.name)] {
			continue
		}
		seen[strings.ToLower(u.name)] = true
		p.argRows = append(p.argRows, u)
	}
}

var flagHeaderRe = regexp.MustCompile(`^(?:-(\w),\s+)?(--[A-Za-z0-9][\w.-]*)(\s+(<[^>\s]+>|\[<[^>\s]+>\]))?(?:\s{2,}(.*))?$`)
var bracketValueRe = regexp.MustCompile(`^\[(possible values|default): (.*)\]$`)

// parseOptionLines folds one Options section line into pending rows. Railway
// uses a compact style (description on the same line) and a next-line style
// (description on deeper lines), including "[possible values: ...]" and
// "[default: ...]" annotations.
func parseOptionLines(indent int, line string, p *parsedHelp) {
	trimmed := strings.TrimSpace(line)
	m := flagHeaderRe.FindStringSubmatch(trimmed)
	if m == nil || m[2] == "" {
		// A deeper line continues the description of the previous row.
		if n := len(p.flagRows); n > 0 && trimmed != "" {
			row := &p.flagRows[n-1]
			if mv := bracketValueRe.FindStringSubmatch(trimmed); mv != nil {
				value := collapseSpaces(mv[2])
				if mv[1] == "possible values" {
					row.desc = joinDesc(row.desc, "(possible values: "+value+")")
				} else {
					row.def = value
				}
				return
			}
			row.desc = joinDesc(row.desc, trimmed)
		}
		return
	}
	p.flagRows = append(p.flagRows, flagRow{
		name:        strings.TrimPrefix(m[2], "--"),
		short:       m[1],
		placeholder: stripBrackets(m[3]),
		desc:        collapseSpaces(m[5]),
	})
}

// joinDesc appends text to a description with a single space.
func joinDesc(desc, text string) string {
	if desc == "" {
		return collapseSpaces(text)
	}
	return desc + " " + collapseSpaces(text)
}

// stripBrackets removes the surrounding placeholder brackets, keeping the
// inner placeholder name. Optional-value markers such as "[<SERVICE>]" keep
// the inner name so the flag still reports a value type.
func stripBrackets(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	s = strings.TrimPrefix(s, "<")
	s = strings.TrimSuffix(s, ">")
	return s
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

// collapseSpaces normalizes runs of whitespace to single spaces.
func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
