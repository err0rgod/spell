package kubectl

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

// doc is the parsed form of one captured kubectl help text.
type doc struct {
	description []string            // prose outside recognized sections
	synopsis    string              // first usage line
	usage       []string            // all usage lines
	children    []child             // subcommands from the command listings
	flags       []spellbook.Flag    // Options and Global Flags entries
	examples    []spellbook.Example // Examples entries
	globalNext  bool                // the next flag section is Global Flags
}

// Parse section identifiers for the kubectl help layout.
const (
	sectionPre      = "pre"
	sectionText     = "text"
	sectionUsage    = "usage"
	sectionFlags    = "flags"
	sectionCommands = "commands"
	sectionExamples = "examples"
)

var (
	// flagRe matches flag lines such as "    -A, --all-namespaces=false:".
	// kubectl prints flags with an optional "=default" value and a
	// terminating colon; the description follows on indented lines.
	flagRe = regexp.MustCompile(`^ {2,8}(?:-(\S), )?--([A-Za-z0-9][A-Za-z0-9.-]*)(=.*)?:\s*$`)
	// durationRe matches a Go duration value such as 0s or 5m.
	durationRe = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?(ns|us|ms|s|m|h)$`)
	// childNameRe validates a discovered subcommand name.
	childNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// kubectlSection classifies an unindented line as a section heading. Group
// headings such as "Basic Commands (Beginner):" and "Available Commands:"
// all mention commands; everything else that is not a known section is prose.
func kubectlSection(line string) (kind string, global bool, ok bool) {
	if line == "" || line[0] == ' ' || line[0] == '\t' {
		return "", false, false
	}
	trimmed := strings.TrimSpace(line)
	if !strings.HasSuffix(trimmed, ":") {
		return "", false, false
	}
	switch trimmed {
	case "Usage:":
		return sectionUsage, false, true
	case "Options:", "Flags:":
		return sectionFlags, false, true
	case "Global Flags:", "Global Options:":
		return sectionFlags, true, true
	case "Examples:":
		return sectionExamples, false, true
	}
	if strings.Contains(strings.ToLower(trimmed), "command") {
		return sectionCommands, false, true
	}
	return "", false, false
}

// parseHelp parses one sanitized kubectl help text. Prose outside recognized
// sections is collected as the command description.
func parseHelp(text string) doc {
	var d doc
	section := sectionPre
	pending := examplePair{}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			pending = flushExamplePair(&d, pending)
			continue
		}
		if kind, global, ok := kubectlSection(line); ok {
			pending = flushExamplePair(&d, pending)
			section = kind
			d.globalNext = global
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
				parseFlagLine(&d, line, d.globalNext)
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
		case sectionExamples:
			pending = parseExampleLine(&d, trimmed, pending)
		}
	}
	flushExamplePair(&d, pending)
	return d
}

// filterBoilerplate drops trailing help boilerplate lines from description
// text so explanations stay informative.
func filterBoilerplate(line string) string {
	if strings.HasPrefix(line, `Use "kubectl `) {
		return ""
	}
	return line
}

// parseFlagLine parses one kubectl option line. Lines that do not match the
// flag shape are wrapped continuations of the previous description.
func parseFlagLine(d *doc, line string, global bool) {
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
	value := strings.TrimPrefix(m[3], "=")
	flag := spellbook.Flag{Name: name, Global: global}
	if short != "" && short != "-" && len([]rune(short)) == 1 {
		flag.Short = short
	}
	flag.Type, flag.Default = flagTypeAndDefault(value)
	d.flags = append(d.flags, flag)
}

// flagTypeAndDefault infers a flag type from the printed default value.
// kubectl prints flags as --name=default so the value is authoritative.
func flagTypeAndDefault(value string) (string, string) {
	if value == "" {
		return "", ""
	}
	if value == "[]" {
		return "stringSlice", ""
	}
	if value == "true" || value == "false" {
		return "bool", value
	}
	if isIntLiteral(value) {
		return "int", value
	}
	if durationRe.MatchString(value) {
		return "duration", value
	}
	if len(value) >= 2 && (value[0] == '\'' && value[len(value)-1] == '\'' ||
		value[0] == '"' && value[len(value)-1] == '"') {
		inner := value[1 : len(value)-1]
		if inner == "" {
			return "string", ""
		}
		return "string", inner
	}
	return "", value
}

// isIntLiteral reports whether value is a plain integer.
func isIntLiteral(value string) bool {
	if value == "" {
		return false
	}
	body := strings.TrimPrefix(value, "-")
	if body == "" {
		return false
	}
	for _, r := range body {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// parseChildLine parses one command listing line such as
// "  create          Create a resource from a file or from stdin". The
// first token is the command name.
func parseChildLine(d *doc, line string) {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return
	}
	name := fields[0]
	if !childNameRe.MatchString(name) {
		return
	}
	d.children = append(d.children, child{name: name, summary: strings.Join(fields[1:], " ")})
}

// examplePair accumulates one Examples entry: an optional comment followed by
// one or more command lines.
type examplePair struct {
	description string
	command     string
}

// parseExampleLine consumes one Examples line and returns the updated pair.
// Comment lines describe the following command; consecutive command lines
// form one multi line example.
func parseExampleLine(d *doc, trimmed string, pending examplePair) examplePair {
	if strings.HasPrefix(trimmed, "#") {
		if pending.command != "" {
			pending = emitExample(d, pending)
		}
		if pending.description != "" {
			pending.description += " " + trimmed
		} else {
			pending.description = trimmed
		}
		return pending
	}
	if pending.command != "" {
		pending.command = joinDescription(pending.command, trimmed)
		return pending
	}
	pending.command = trimmed
	return pending
}

// flushExamplePair emits a finished pair and returns an empty one.
func flushExamplePair(d *doc, pending examplePair) examplePair {
	if pending.command == "" {
		return examplePair{}
	}
	return emitExample(d, pending)
}

// emitExample appends the pair to the entry examples, capped at maxExamples.
func emitExample(d *doc, pending examplePair) examplePair {
	if len(d.examples) < maxExamples {
		d.examples = append(d.examples, spellbook.Example{
			Command:     pending.command,
			Description: pending.description,
		})
	}
	return examplePair{}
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
