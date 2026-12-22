package docker

import (
	"regexp"
	"strings"

	"spell/internal/spellbook"
)

// child is a subcommand discovered in a parent help text.
type child struct {
	name    string
	summary string
	plugin  bool // the listing marked the command as a CLI plugin
}

// doc is the parsed form of one captured docker help text.
type doc struct {
	description []string            // prose outside recognized sections
	synopsis    string              // first usage line
	usage       []string            // all usage lines
	children    []child             // subcommands from the command listings
	flags       []spellbook.Flag    // Options, Flags, and Global Options entries
	aliases     []string            // alternate command paths from Aliases
	examples    []spellbook.Example // Examples entries
	flagGlobal  bool                // the current flag section is Global Options
}

// Parse section identifiers for the docker help layout.
const (
	sectionPre      = "pre"
	sectionText     = "text"
	sectionUsage    = "usage"
	sectionFlags    = "flags"
	sectionCommands = "commands"
	sectionAliases  = "aliases"
	sectionExamples = "examples"
)

var (
	// flagRe matches flag lines such as "  -a, --attach list   Attach to STDIN".
	flagRe = regexp.MustCompile(`^ +(?:-(\S), )?--([A-Za-z0-9][A-Za-z0-9_.-]*)(\[=true\|false\])?(.*)$`)
	// typeTokenRe splits a flag type token such as string[="default"].
	typeTokenRe = regexp.MustCompile(`^([A-Za-z0-9_]+)(\[=.*\])?$`)
	// childNameRe validates a discovered subcommand name.
	childNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
)

// dockerSection classifies an unindented line as a section heading. It
// returns the section identifier, whether the flag section is a global
// options section, and whether the line is a heading at all. Docker CLI and
// plugins vary between "Options:", "Flags:", "Usage" without a colon, and
// command list headings that end in Commands.
func dockerSection(line string) (kind string, global bool, ok bool) {
	if line == "" || line[0] == ' ' || line[0] == '\t' {
		return "", false, false
	}
	heading := strings.TrimSuffix(strings.TrimSpace(line), ":")
	lower := strings.ToLower(heading)
	if lower == "usage" || strings.HasPrefix(lower, "usage:") || strings.HasPrefix(lower, "usage ") {
		// Either a bare "Usage" heading with the usage lines indented
		// below, or "Usage:  docker run [OPTIONS] ..." with the command
		// line printed on the heading line itself.
		return sectionUsage, false, true
	}
	switch lower {
	case "options", "flags":
		return sectionFlags, false, true
	case "global options", "global flags":
		return sectionFlags, true, true
	case "aliases":
		return sectionAliases, false, true
	case "examples":
		return sectionExamples, false, true
	}
	if strings.HasSuffix(lower, "commands") {
		return sectionCommands, false, true
	}
	return "", false, false
}

// parseHelp parses one sanitized docker help text. Prose that is not part of
// a recognized section is collected as the command description.
func parseHelp(text string) doc {
	var d doc
	section := sectionPre
	pendingComment := ""
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if kind, global, ok := dockerSection(line); ok {
			section = kind
			if kind == sectionFlags {
				d.flagGlobal = global
			}
			if kind == sectionUsage {
				d.usage, d.synopsis = appendUsageHeading(d.usage, d.synopsis, trimmed)
			}
			pendingComment = ""
			continue
		}
		indented := line[0] == ' ' || line[0] == '\t'
		switch section {
		case sectionPre, sectionText:
			d.description = append(d.description, filterBoilerplate(trimmed))
		case sectionUsage:
			if indented {
				d.usage = append(d.usage, trimmed)
				if d.synopsis == "" {
					d.synopsis = trimmed
				}
			} else {
				// Unindented prose ends the usage block.
				section = sectionText
				d.description = append(d.description, filterBoilerplate(trimmed))
			}
		case sectionFlags:
			if indented {
				parseFlagLine(&d, line)
			} else {
				section = sectionText
				d.description = append(d.description, filterBoilerplate(trimmed))
			}
		case sectionCommands:
			if indented {
				parseChildLine(&d, line)
			} else {
				section = sectionText
				d.description = append(d.description, filterBoilerplate(trimmed))
			}
		case sectionAliases:
			if indented {
				d.aliases = appendAliases(d.aliases, trimmed)
			} else {
				section = sectionText
				d.description = append(d.description, filterBoilerplate(trimmed))
			}
		case sectionExamples:
			if indented {
				pendingComment = parseExampleLine(&d, trimmed, pendingComment)
			} else {
				section = sectionText
				d.description = append(d.description, filterBoilerplate(trimmed))
			}
		}
	}
	return d
}

// appendUsageHeading captures usage text printed on the "Usage:  docker ..."
// heading line itself.
func appendUsageHeading(usage []string, synopsis, heading string) ([]string, string) {
	rest := strings.TrimSpace(strings.TrimPrefix(heading, "Usage"))
	rest = strings.TrimSpace(strings.TrimPrefix(rest, ":"))
	if rest == "" {
		return usage, synopsis
	}
	usage = append(usage, rest)
	if synopsis == "" {
		synopsis = rest
	}
	return usage, synopsis
}

// filterBoilerplate drops trailing help boilerplate lines from description
// text so explanations stay informative.
func filterBoilerplate(line string) string {
	if strings.HasPrefix(line, "Run '") || strings.HasPrefix(line, `Use "docker `) {
		return ""
	}
	return line
}

// parseFlagLine parses one Options, Flags, or Global Options line. Lines that
// do not match the flag shape are wrapped continuations of the previous
// description.
func parseFlagLine(d *doc, line string) {
	m := flagRe.FindStringSubmatch(line)
	if m == nil {
		trimmed := strings.TrimSpace(line)
		if len(d.flags) > 0 {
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
	typeToken := ""
	description := ""
	if body != "" {
		if lead >= 2 {
			// The description starts after the aligned column gap.
			description = body
		} else {
			// A bare type word follows the flag name; the description
			// starts at the first run of two or more spaces.
			if idx := strings.Index(body, "  "); idx >= 0 {
				typeToken = strings.TrimSpace(body[:idx])
				description = strings.TrimSpace(body[idx:])
			} else {
				typeToken = body
			}
		}
	}
	flag := spellbook.Flag{Name: name, Description: description, Global: d.flagGlobal}
	if short != "" && short != "-" && len([]rune(short)) == 1 {
		flag.Short = short
	}
	switch {
	case m[3] != "":
		// Some plugins spell optional booleans as --flag[=true|false].
		flag.Type = "bool"
	case typeToken != "":
		flag.Type = normalizeTypeToken(typeToken)
		flag.Repeatable = repeatableType(flag.Type)
	default:
		flag.Type = "bool"
	}
	flag.Description, flag.Default = splitDefault(description)
	d.flags = append(d.flags, flag)
}

// normalizeTypeToken strips an optional value marker from a type token such
// as string[="default"].
func normalizeTypeToken(token string) string {
	if m := typeTokenRe.FindStringSubmatch(token); m != nil {
		return m[1]
	}
	return token
}

// repeatableType reports whether a docker flag type holds multiple values.
func repeatableType(typ string) bool {
	switch typ {
	case "list", "stringArray", "strings", "map":
		return true
	}
	return false
}

// splitDefault extracts a trailing "(default X)" clause from a flag
// description into the flag Default field. Values printed as "(default: x)"
// are prose and stay in the description.
func splitDefault(desc string) (string, string) {
	const marker = "(default "
	idx := strings.LastIndex(desc, marker)
	if idx < 0 || !strings.HasSuffix(desc, ")") {
		return desc, ""
	}
	value := desc[idx+len(marker) : len(desc)-1]
	if value == "" || strings.ContainsAny(value, "()") {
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

// parseChildLine parses one command listing line such as
// "  agent*      Docker AI Agent Runner". The first token is the command
// name; a trailing * marks a CLI plugin command.
func parseChildLine(d *doc, line string) {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return
	}
	name := strings.TrimSuffix(fields[0], "*")
	if !childNameRe.MatchString(name) {
		return
	}
	d.children = append(d.children, child{
		name:    name,
		summary: strings.Join(fields[1:], " "),
		plugin:  strings.HasSuffix(fields[0], "*"),
	})
}

// appendAliases records alternate command paths from an Aliases section.
// Aliases are printed as full command lines such as
// "docker container run, docker run".
func appendAliases(list []string, line string) []string {
	for _, part := range strings.Split(line, ",") {
		part = strings.TrimSpace(part)
		part = strings.TrimPrefix(part, toolName+" ")
		if part != "" {
			list = append(list, part)
		}
	}
	return list
}

// parseExampleLine consumes one Examples line and returns the updated pending
// description. Lines starting with "$ " are example commands; other lines
// describe the following command. Prose that never precedes a command is
// dropped so explanations stay clean.
func parseExampleLine(d *doc, trimmed, pending string) string {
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
	return joinDescription(pending, trimmed)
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
