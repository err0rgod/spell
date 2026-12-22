package cloudflare

import (
	"regexp"
	"strings"

	"spell/internal/spellbook"
)

// parsedHelp is the structured view of one captured cf help text.
type parsedHelp struct {
	Synopsis    string
	Description string
	Notes       string
	Commands    []listing
	Positionals []parsedArg
	Options     []parsedFlag
	Global      []parsedFlag
	Examples    []spellbook.Example
	Usage       []string
}

// listing is one child command row in a Commands section.
type listing struct {
	Child       string
	Placeholder string
	Summary     string
}

// parsedFlag is one option row with its yargs annotation trail resolved.
type parsedFlag struct {
	Name       string
	Short      string
	Type       string
	Desc       string
	Default    string
	Required   bool
	Repeatable bool

	choices     []string
	placeholder string
	raw         []string
}

// parsedArg is one positional argument from a Positionals section.
type parsedArg struct {
	Name       string
	Desc       string
	Type       string
	Default    string
	Required   bool
	Variadic   bool
	Repeatable bool

	raw []string
}

// sectionNames maps recognized cf help headings (lowercased, colon stripped)
// to internal section keys. Headings sit alone at column zero.
var sectionNames = map[string]string{
	"commands":     "commands",
	"options":      "options",
	"global flags": "global",
	"positionals":  "positionals",
	"arguments":    "positionals",
	"examples":     "examples",
}

// groupHeadingMaxLen is the length under which a stray column zero line inside
// a section is treated as a table group heading and dropped rather than as
// trailing note prose.
const groupHeadingMaxLen = 24

var (
	cmdLineRe     = regexp.MustCompile(`^\s{0,8}(cf|cloudflare)\s+(.*)$`)
	cmdDescRe     = regexp.MustCompile(`^(.*?)\s{2,}(\S.*)$`)
	validChildRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	placeholderRe = regexp.MustCompile(`^(\[[^\]\s]*\]|<[^>\s]*>|\.\.\.)$`)
	flagStartRe   = regexp.MustCompile(`^\s*(?:-[A-Za-z]\s*,\s*)?(--[A-Za-z0-9][A-Za-z0-9_.-]*|-[A-Za-z])(?:\s|$)`)
	flagHeaderRe  = regexp.MustCompile(`^(?:-([A-Za-z])\s*,\s+)?(?:--|-)([A-Za-z0-9][A-Za-z0-9_.-]*)(?:\s+<([^>\s]+)>)?`)
	argLineRe     = regexp.MustCompile(`^\s{1,8}([A-Za-z][A-Za-z0-9_.-]*?)\s{2,}(\S.*)$`)
	typeAnnRe     = regexp.MustCompile(`\[(boolean|string|number|array|count)\]\s*$`)
	keyedAnnRe    = regexp.MustCompile(`\[(default|required|choices)(?::\s*((?:[^\]\[]|\[[^\]]*\])*))?\]\s*$`)
	exampleCmdRe  = regexp.MustCompile(`^(cf|cloudflare)\s+\S`)
)

// parseHelp structures one sanitized cf help text. parentPath is the command
// path of the help text itself; it is used to strip the parent prefix from
// rows in the Commands section.
func parseHelp(text string, parentPath []string) *parsedHelp {
	p := &parsedHelp{}
	lines := strings.Split(text, "\n")
	i := 0
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	if i >= len(lines) {
		return p
	}
	p.Synopsis = strings.TrimSpace(lines[i])
	if p.Synopsis != "" {
		p.Usage = []string{p.Synopsis}
	}
	i++

	buckets := map[string][]string{}
	cur := "description"
	seenHeading := false
	for ; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		atColumnZero := trimmed != "" && !strings.HasPrefix(line, " ")
		if atColumnZero {
			if kind, ok := sectionNames[strings.ToLower(strings.TrimSuffix(trimmed, ":"))]; ok {
				cur = kind
				seenHeading = true
				continue
			}
			if seenHeading {
				if len([]rune(trimmed)) <= groupHeadingMaxLen {
					// A table group heading, for example "Options" variants or
					// nested listing headings; not help content.
					continue
				}
				buckets["notes"] = append(buckets["notes"], line)
				continue
			}
		}
		buckets[cur] = append(buckets[cur], line)
	}

	p.Description = joinParagraphs(buckets["description"])
	p.Notes = joinParagraphs(buckets["notes"])
	p.Commands = parseCommands(buckets["commands"], parentPath)
	p.Positionals = parsePositionals(buckets["positionals"])
	p.Options = parseFlags(buckets["options"])
	p.Global = parseFlags(buckets["global"])
	p.Examples = parseExamples(buckets["examples"])
	return p
}

// parseCommands reads child command rows from a Commands section. Wrapped
// description lines are joined into the previous row. A row is accepted only
// when the first token after the parent path is a plausible command name.
func parseCommands(lines []string, parentPath []string) []listing {
	var out []listing
	var cur *listing
	flush := func() {
		if cur != nil {
			out = append(out, *cur)
			cur = nil
		}
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		m := cmdLineRe.FindStringSubmatch(line)
		if m == nil {
			if cur != nil && strings.HasPrefix(line, " ") {
				cur.Summary = joinText(cur.Summary, trimmed)
			}
			continue
		}
		tokens := strings.Fields(m[2])
		i := 0
		for _, want := range parentPath {
			if i < len(tokens) && tokens[i] == want {
				i++
			} else {
				break
			}
		}
		if i >= len(tokens) || !validChildRe.MatchString(tokens[i]) {
			// A wrapped description line that happens to start with the
			// binary token, or a malformed row.
			if cur != nil {
				cur.Summary = joinText(cur.Summary, trimmed)
			}
			continue
		}
		child := tokens[i]
		ph := ""
		if i+1 < len(tokens) && placeholderRe.MatchString(tokens[i+1]) {
			ph = tokens[i+1]
		}
		desc := ""
		if dm := cmdDescRe.FindStringSubmatch(m[2]); dm != nil {
			desc = collapseSpaces(dm[2])
		}
		flush()
		cur = &listing{Child: child, Placeholder: ph, Summary: desc}
	}
	flush()
	return out
}

// parseFlags reads option rows from one flag section. A row starts at a line
// whose first non-space text is a flag token; every following indented line is
// a wrapped continuation. Trailing yargs annotations such as [boolean],
// [default: x], and [choices: a, b] are peeled off the joined text.
func parseFlags(lines []string) []parsedFlag {
	var out []parsedFlag
	var cur *parsedFlag
	flush := func() {
		if cur != nil {
			cur.finalize()
			out = append(out, *cur)
			cur = nil
		}
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if flagStartRe.MatchString(line) {
			flush()
			cur = &parsedFlag{}
			rest := trimmed
			if h := flagHeaderRe.FindStringSubmatch(trimmed); h != nil {
				cur.Short = h[1]
				cur.Name = h[2]
				cur.placeholder = h[3]
				rest = strings.TrimSpace(trimmed[len(h[0]):])
			} else {
				fields := strings.Fields(trimmed)
				cur.Name = strings.TrimLeft(fields[0], "-")
				rest = strings.Join(fields[1:], " ")
			}
			cur.raw = append(cur.raw, rest)
			continue
		}
		if cur != nil {
			cur.raw = append(cur.raw, trimmed)
		}
	}
	flush()
	return out
}

// finalize joins wrapped lines and strips the trailing annotation trail.
func (f *parsedFlag) finalize() {
	joined := collapseSpaces(strings.Join(f.raw, " "))
	for {
		s := strings.TrimSpace(joined)
		if s == "" {
			break
		}
		if m := typeAnnRe.FindStringSubmatch(s); m != nil {
			f.Type = m[1]
			if m[1] == "array" {
				f.Repeatable = true
			}
			joined = strings.TrimSpace(s[:len(s)-len(m[0])])
			continue
		}
		if m := keyedAnnRe.FindStringSubmatch(s); m != nil {
			switch m[1] {
			case "default":
				f.Default = normalizeDefault(m[2])
			case "required":
				f.Required = strings.TrimSpace(m[2]) == "" || strings.EqualFold(strings.TrimSpace(m[2]), "true")
			case "choices":
				f.choices = splitChoices(m[2])
			}
			joined = strings.TrimSpace(s[:len(s)-len(m[0])])
			continue
		}
		break
	}
	f.Desc = strings.TrimSpace(joined)
	if len(f.choices) > 0 {
		list := "Allowed values: " + strings.Join(f.choices, ", ")
		if f.Desc == "" {
			f.Desc = list
		} else {
			f.Desc += " " + list
		}
	}
	if f.Type == "" && f.placeholder != "" {
		f.Type = strings.ToLower(f.placeholder)
	}
	f.raw = nil
}

// parsePositionals reads the Positionals section into argument descriptors.
func parsePositionals(lines []string) []parsedArg {
	var out []parsedArg
	var cur *parsedArg
	flush := func() {
		if cur != nil {
			cur.finalize()
			out = append(out, *cur)
			cur = nil
		}
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if m := argLineRe.FindStringSubmatch(line); m != nil {
			flush()
			name := m[1]
			variadic := strings.HasSuffix(name, "..")
			name = strings.TrimSuffix(name, "..")
			repeatable := variadic
			cur = &parsedArg{Name: name, Variadic: variadic, Repeatable: repeatable}
			cur.raw = []string{m[2]}
			continue
		}
		if cur != nil {
			cur.raw = append(cur.raw, trimmed)
		}
	}
	flush()
	return out
}

// finalize joins wrapped lines and strips trailing annotations from a
// positional argument description, appending choice lists to the description.
func (a *parsedArg) finalize() {
	joined := collapseSpaces(strings.Join(a.raw, " "))
	var choices []string
	for {
		s := strings.TrimSpace(joined)
		if s == "" {
			break
		}
		if m := typeAnnRe.FindStringSubmatch(s); m != nil {
			a.Type = m[1]
			joined = strings.TrimSpace(s[:len(s)-len(m[0])])
			continue
		}
		if m := keyedAnnRe.FindStringSubmatch(s); m != nil {
			switch m[1] {
			case "default":
				a.Default = normalizeDefault(m[2])
			case "required":
				a.Required = strings.TrimSpace(m[2]) == "" || strings.EqualFold(strings.TrimSpace(m[2]), "true")
			case "choices":
				choices = splitChoices(m[2])
			}
			joined = strings.TrimSpace(s[:len(s)-len(m[0])])
			continue
		}
		break
	}
	a.Desc = strings.TrimSpace(joined)
	if len(choices) > 0 {
		list := "Allowed values: " + strings.Join(choices, ", ")
		if a.Desc == "" {
			a.Desc = list
		} else {
			a.Desc += " " + list
		}
	}
	a.raw = nil
}

// parseExamples reads an Examples section. cf lists each example as a command
// line followed by two or more spaces and an inline description.
func parseExamples(lines []string) []spellbook.Example {
	var out []spellbook.Example
	var comment string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			comment = strings.TrimSpace(strings.TrimPrefix(trimmed, "#"))
			continue
		}
		if exampleCmdRe.MatchString(trimmed) {
			cmd, desc := splitInlineDesc(trimmed)
			out = append(out, spellbook.Example{Command: cmd, Description: joinText(comment, desc)})
			comment = ""
			continue
		}
		if len(out) > 0 {
			out[len(out)-1].Description = joinText(out[len(out)-1].Description, trimmed)
			continue
		}
		comment = joinText(comment, trimmed)
	}
	return out
}

// splitInlineDesc splits "cmd  description" at the first run of two or more
// spaces. When there is no such run the whole line is the command.
func splitInlineDesc(s string) (string, string) {
	if m := cmdDescRe.FindStringSubmatch(s); m != nil {
		return collapseSpaces(m[1]), collapseSpaces(m[2])
	}
	return collapseSpaces(s), ""
}

// collapseSpaces trims and collapses all whitespace runs to single spaces.
func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// joinText joins the non-empty parts with single spaces.
func joinText(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " ")
}

// joinParagraphs joins wrapped lines within a paragraph and keeps paragraphs
// separated by blank lines apart.
func joinParagraphs(lines []string) string {
	var paras []string
	var cur []string
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			if len(cur) > 0 {
				paras = append(paras, strings.Join(cur, " "))
				cur = nil
			}
			continue
		}
		cur = append(cur, strings.TrimSpace(line))
	}
	if len(cur) > 0 {
		paras = append(paras, strings.Join(cur, " "))
	}
	return strings.Join(paras, "\n\n")
}

// normalizeDefault cleans a captured [default: x] value.
func normalizeDefault(s string) string {
	s = collapseSpaces(s)
	s = strings.Trim(s, `"`)
	if s == "[" {
		// yargs renders an empty array default as "[]"; the closing bracket is
		// consumed by the annotation match.
		return "[]"
	}
	return s
}

// splitChoices splits a captured [choices: a, b] value list, unquoting each
// entry.
func splitChoices(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		p = strings.Trim(p, `"`)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
