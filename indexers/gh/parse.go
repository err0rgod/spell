package gh

import (
	"regexp"
	"strings"

	"spell/internal/spellbook"
)

// child is a subcommand discovered in a parent help text.
type child struct {
	name    string
	summary string
}

// doc is the parsed form of one captured gh help text.
type doc struct {
	description []string            // prose before the first heading
	extra       []string            // ARGUMENTS and other prose sections
	synopsis    string              // first usage line
	usage       []string            // all usage lines
	children    []child             // subcommands listed under group headings
	flags       []spellbook.Flag    // FLAGS and INHERITED FLAGS entries
	aliases     []string            // alias command paths from ALIASES
	examples    []spellbook.Example // EXAMPLES entries
}

// Parse section identifiers for the gh help layout.
const (
	sectionPre       = "pre"
	sectionUsage     = "usage"
	sectionCommands  = "commands"
	sectionFlags     = "flags"
	sectionInherited = "inherited"
	sectionAliases   = "aliases"
	sectionExtra     = "extra"
	sectionExamples  = "examples"
	sectionSkip      = "skip"
)

var (
	// headingRe matches gh section headings such as USAGE or INHERITED FLAGS.
	headingRe = regexp.MustCompile(`^[A-Z][A-Z0-9 ]*$`)
	// childRe matches subcommand lines such as "  auth:  Authenticate gh and git with GitHub".
	childRe = regexp.MustCompile(`^ {2}([A-Za-z0-9_.-]+): +(\S.*)$`)
	// flagRe matches flag lines such as "  -R, --repo [HOST/]OWNER/REPO   Select another repository".
	flagRe = regexp.MustCompile(`^ +(?:-(\S), )?--([A-Za-z0-9][A-Za-z0-9_-]*)(\[=true\|false\])?(.*)$`)
)

// sectionFor maps a heading to the parser section that consumes its body.
// HELP TOPICS entries are help topics rather than commands, so their body is
// skipped entirely.
func sectionFor(heading string) string {
	switch heading {
	case "USAGE":
		return sectionUsage
	case "FLAGS":
		return sectionFlags
	case "INHERITED FLAGS":
		return sectionInherited
	case "ALIASES":
		return sectionAliases
	case "ARGUMENTS":
		return sectionExtra
	case "EXAMPLES":
		return sectionExamples
	case "HELP TOPICS", "LEARN MORE":
		return sectionSkip
	}
	if strings.HasSuffix(heading, "COMMANDS") {
		return sectionCommands
	}
	return sectionExtra
}

// isHeading reports whether a line is a gh section heading. Headings are
// unindented, fully uppercase words.
func isHeading(line string) bool {
	if line == "" || line[0] == ' ' {
		return false
	}
	return headingRe.MatchString(line)
}

// parseHelp parses one sanitized gh help text.
func parseHelp(text string) doc {
	var d doc
	section := sectionPre
	pendingComment := ""
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if isHeading(line) {
			section = sectionFor(trimmed)
			pendingComment = ""
			continue
		}
		switch section {
		case sectionPre:
			if trimmed != "" {
				d.description = append(d.description, trimmed)
			}
		case sectionExtra:
			if trimmed != "" {
				d.extra = append(d.extra, trimmed)
			}
		case sectionUsage:
			if trimmed != "" && line != trimmed {
				d.usage = append(d.usage, trimmed)
				if d.synopsis == "" {
					d.synopsis = trimmed
				}
			}
		case sectionCommands:
			if m := childRe.FindStringSubmatch(line); m != nil {
				d.children = append(d.children, child{name: m[1], summary: strings.TrimSpace(m[2])})
			}
		case sectionFlags, sectionInherited:
			parseFlagLine(&d, line, section == sectionInherited)
		case sectionAliases:
			if trimmed != "" && line != trimmed {
				d.aliases = appendAliases(d.aliases, trimmed)
			}
		case sectionExamples:
			pendingComment = parseExampleLine(&d, trimmed, pendingComment)
		}
	}
	return d
}

// parseFlagLine parses one FLAGS or INHERITED FLAGS line. Lines that do not
// match the flag shape are treated as wrapped continuations of the previous
// flag description.
func parseFlagLine(d *doc, line string, inherited bool) {
	m := flagRe.FindStringSubmatch(line)
	if m == nil {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && line != trimmed && len(d.flags) > 0 {
			last := &d.flags[len(d.flags)-1]
			last.Description = joinDescription(last.Description, trimmed)
		}
		return
	}
	short := m[1]
	name := m[2]
	rest := m[4]
	lead := len(rest) - len(strings.TrimLeft(rest, " "))
	body := strings.TrimLeft(rest, " ")
	placeholder := ""
	description := ""
	if body != "" {
		if lead >= 2 {
			// The description starts after the aligned column gap.
			description = body
		} else {
			// A value placeholder follows the flag name; the description
			// starts at the first run of two or more spaces.
			if idx := strings.Index(body, "  "); idx >= 0 {
				placeholder = strings.TrimSpace(body[:idx])
				description = strings.TrimSpace(body[idx:])
			} else {
				placeholder = body
			}
		}
	}
	flag := spellbook.Flag{Name: name, Description: description, Global: inherited}
	if short != "" && short != "-" && len([]rune(short)) == 1 {
		flag.Short = short
	}
	switch {
	case m[3] != "":
		// gh spells optional booleans as --flag[=true|false].
		flag.Type = "bool"
	case placeholder != "":
		flag.Type = placeholder
		if placeholder == "strings" {
			flag.Repeatable = true
		}
	default:
		// gh help always annotates booleans, but treat a bare flag as
		// boolean to stay correct for future output shapes.
		flag.Type = "bool"
	}
	flag.Description, flag.Default = splitDefault(description)
	d.flags = append(d.flags, flag)
}

// splitDefault extracts a trailing "(default X)" clause from a flag
// description into the flag Default field.
func splitDefault(desc string) (string, string) {
	const marker = "(default "
	idx := strings.LastIndex(desc, marker)
	if idx < 0 || !strings.HasSuffix(desc, ")") {
		return desc, ""
	}
	value := desc[idx+len(marker) : len(desc)-1]
	if value == "" || strings.ContainsAny(value, ")(") {
		return desc, ""
	}
	return strings.TrimSpace(desc[:idx]), unquote(value)
}

// unquote strips one layer of surrounding double quotes.
func unquote(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
}

// appendAliases records alias command paths from an ALIASES section. Aliases
// are printed as full command lines such as "gh pr new".
func appendAliases(list []string, line string) []string {
	fields := strings.Fields(line)
	if len(fields) > 1 && fields[0] == toolName {
		fields = fields[1:]
	}
	if len(fields) == 0 {
		return list
	}
	return append(list, strings.Join(fields, " "))
}

// parseExampleLine consumes one EXAMPLES line and returns the updated pending
// comment. Comments describe the following "$ gh ..." command; indented lines
// continue the previous command when gh wraps long examples.
func parseExampleLine(d *doc, trimmed, pending string) string {
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "#") {
		if pending != "" {
			return pending + " " + trimmed
		}
		return trimmed
	}
	if strings.HasPrefix(trimmed, "$ ") {
		command := strings.TrimSpace(strings.TrimPrefix(trimmed, "$ "))
		d.examples = append(d.examples, spellbook.Example{Command: command, Description: pending})
		return ""
	}
	if len(d.examples) > 0 {
		last := &d.examples[len(d.examples)-1]
		last.Command = joinDescription(strings.TrimSuffix(last.Command, "\\"), trimmed)
	}
	return pending
}

// joinDescription concatenates two description fragments with normalized
// single spaces.
func joinDescription(a, b string) string {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + " " + b
}
