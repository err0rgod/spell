package az

import (
	"regexp"
	"strings"
)

// help document section kinds found in az help output.
const (
	commandKind = "Command"
	groupKind   = "Group"
)

// namedSummary is one child listed under "Subgroups:" or "Commands:".
type namedSummary struct {
	name    string
	Summary string
}

// azFlag is one parsed argument line with its wrapped description.
type azFlag struct {
	Name  string
	Short string
	Desc  string
}

// azExample is one parsed example block.
type azExample struct {
	Desc    string
	Command string
}

// helpDoc is the parsed structure of one az help page.
type helpDoc struct {
	Kind     string
	Summary  string
	LongDesc string
	Args     []azFlag
	Global   []azFlag
	Examples []azExample
	Children []namedSummary
}

// section is one unindented header plus its indented content lines.
type section struct {
	header string
	lines  []string
}

// splitSections walks the raw text and groups indented lines under the
// preceding unindented header line. az help always prints section headers
// unindented; everything else is indented content.
func splitSections(text string) []section {
	var out []section
	var cur *section
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			out = append(out, section{header: strings.TrimSpace(line)})
			cur = &out[len(out)-1]
			continue
		}
		if cur == nil {
			continue
		}
		cur.lines = append(cur.lines, line)
	}
	return out
}

// childLineRE matches a "Subgroups:"/"Commands:" entry such as
// "    account               : Manage Azure subscription information."
// or "    dls         [Preview] : Manage Data Lake Store accounts.".
var childLineRE = regexp.MustCompile(`^    (\S+)\s*(?:\[(Preview|Deprecated|Experimental)\])?\s*:\s*(.*)$`)

// indentOf returns the number of leading spaces of a sanitized line.
func indentOf(line string) int {
	n := 0
	for n < len(line) && line[n] == ' ' {
		n++
	}
	return n
}

// stripStateMarkers removes preview/deprecated markers from listing names.
func stripStateMarkers(name string) string {
	name = strings.TrimSpace(name)
	for _, marker := range []string{" [Preview]", " [Deprecated]", " [Experimental]"} {
		name = strings.ReplaceAll(name, marker, "")
	}
	return name
}

// knownSections maps unindented az help headers to their parse behavior.
var (
	argSections = map[string]bool{
		"Arguments":          true,
		"Advanced Arguments": true,
	}
	childSections = map[string]bool{
		"Subgroups:": true,
		"Commands:":  true,
	}
)

// parseHelp parses one sanitized az help page.
func parseHelp(text string) *helpDoc {
	doc := &helpDoc{}
	for _, sec := range splitSections(text) {
		switch {
		case sec.header == commandKind || sec.header == groupKind:
			doc.Kind = sec.header
			parseHeader(sec.lines, doc)
		case argSections[sec.header]:
			doc.Args = append(doc.Args, parseFlagSection(sec.lines)...)
		case sec.header == "Global Arguments":
			doc.Global = append(doc.Global, parseFlagSection(sec.lines)...)
		case sec.header == "Examples":
			doc.Examples = append(doc.Examples, parseExamples(sec.lines)...)
		case childSections[sec.header]:
			doc.Children = append(doc.Children, parseChildren(sec.lines)...)
		}
	}
	return doc
}

// parseHeader parses the "Command"/"Group" block: a name line such as
// "    az vm list : List details of Virtual Machines." followed by indented
// description continuation lines.
func parseHeader(lines []string, doc *helpDoc) {
	summary := ""
	var cont []string
	started := false
	for _, line := range lines {
		indent := indentOf(line)
		if !started {
			if indent != 4 {
				continue
			}
			started = true
			trimmed := strings.TrimSpace(line)
			if idx := strings.Index(trimmed, " : "); idx >= 0 {
				summary = strings.TrimSpace(trimmed[idx+3:])
				continue
			}
			// Root help prints "    az" with no description.
			continue
		}
		if indent < 8 {
			break
		}
		cont = append(cont, strings.TrimSpace(line))
	}
	joined := summary
	if extra := strings.Join(cont, " "); extra != "" {
		if joined == "" {
			joined = extra
		} else {
			joined = joined + " " + extra
		}
	}
	doc.Summary = firstSentence(joined)
	doc.LongDesc = strings.Join(strings.Fields(joined), " ")
}

// flagLineRE matches an argument line such as
// "    --resource-group -g : Name of resource group.".
var flagLineRE = regexp.MustCompile(`^    (?P<name>--\S+)(?:\s+(?P<short>-[A-Za-z]))?\s*:\s*(?P<rest>.*)$`)

// parseFlagSection parses an "Arguments"/"Global Arguments" section. New
// argument lines are indented exactly four spaces; deeper lines wrap the
// previous description.
func parseFlagSection(lines []string) []azFlag {
	var out []azFlag
	for _, line := range lines {
		indent := indentOf(line)
		m := flagLineRE.FindStringSubmatch(line)
		if indent == 4 && m != nil {
			// flagLineRE groups: 1 name, 2 short alias, 3 description.
			name := strings.TrimPrefix(m[1], "--")
			out = append(out, azFlag{
				Name:  name,
				Short: strings.TrimPrefix(m[2], "-"),
				Desc:  strings.TrimSpace(m[3]),
			})
			continue
		}
		if indent > 4 && len(out) > 0 {
			out[len(out)-1].Desc = joinWords(out[len(out)-1].Desc, strings.TrimSpace(line))
		}
	}
	// Trimmed, unwrapped descriptions: collapse whitespace.
	for i := range out {
		out[i].Desc = strings.Join(strings.Fields(out[i].Desc), " ")
	}
	return out
}

// parseChildren parses a "Subgroups:"/"Commands:" listing.
func parseChildren(lines []string) []namedSummary {
	var out []namedSummary
	for _, line := range lines {
		indent := indentOf(line)
		m := childLineRE.FindStringSubmatch(line)
		if indent == 4 && m != nil {
			// childLineRE groups: 1 name, 2 state marker, 3 summary.
			out = append(out, namedSummary{
				name:    stripStateMarkers(m[1]),
				Summary: strings.TrimSpace(m[3]),
			})
			continue
		}
		if indent > 4 && len(out) > 0 {
			out[len(out)-1].Summary = joinWords(out[len(out)-1].Summary, strings.TrimSpace(line))
		}
	}
	return out
}

// azWrapWidth is the column width az uses to wrap example command lines in
// non-tty output (Python shutil.get_terminal_size fallback). A line of
// exactly this length was force-broken mid-token and rejoins without a
// space; shorter lines broke at a word boundary.
const azWrapWidth = 100

// parseExamples parses the "Examples" section. In az output each example is
// a description line (four space indent) followed by the command (eight or
// more spaces, starting with the tool name), so a description belongs to the
// command printed after it. Long commands wrap with continuations indented
// to the same depth.
func parseExamples(lines []string) []azExample {
	var out []azExample
	desc := ""
	prevLen := 0
	prevLine := ""
	for _, line := range lines {
		indent := indentOf(line)
		trimmed := strings.TrimSpace(line)
		switch {
		case indent >= 8 && strings.HasPrefix(trimmed, "az "):
			out = append(out, azExample{Desc: desc, Command: trimmed})
			desc = ""
		case indent >= 8 && len(out) > 0 && out[len(out)-1].Command != "":
			// Wrapped command line continuation. az wraps examples at a
			// fixed width; a previous line of exactly that width was
			// force-broken mid-token. A previous line ending in "-" broke
			// a hyphenated token at the hyphen. Both rejoin without a
			// space; anything else broke at a word boundary.
			joiner := " "
			if prevLen == azWrapWidth || strings.HasSuffix(prevLine, "-") {
				joiner = ""
			}
			out[len(out)-1].Command += joiner + trimmed
		case indent >= 4:
			desc = joinWords(desc, trimmed)
		}
		prevLen = len(line)
		prevLine = line
	}
	return out
}

// joinWords concatenates two fragments with a single space, dropping
// empties.
func joinWords(a, b string) string {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	switch {
	case a == "":
		return b
	case b == "":
		return a
	default:
		return a + " " + b
	}
}
