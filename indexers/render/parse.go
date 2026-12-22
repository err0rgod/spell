package render

import (
	"regexp"
	"strings"

	"spell/internal/spellbook"
)

// parsedHelp is the structured view of one captured render help text.
type parsedHelp struct {
	Title       string
	Description string
	Details     string
	Notes       string
	Usage       []string
	Subcommands []listing
	Flags       []parsedFlag
	Inherited   []parsedFlag
	Examples    []spellbook.Example
}

// listing is one child command row in a SUBCOMMANDS section.
type listing struct {
	Name    string
	Summary string
	Aliases []string
}

// parsedFlag is one option row from a FLAGS style section.
type parsedFlag struct {
	Name        string
	Short       string
	Type        string
	Desc        string
	placeholder string
	raw         []string
}

// renderSections maps recognized render help headings (upper case at column
// zero) to internal section keys.
var renderSections = map[string]string{
	"usage":           "usage",
	"subcommands":     "subcommands",
	"commands":        "subcommands",
	"flags":           "flags",
	"options":         "flags",
	"inherited flags": "inherited",
	"global flags":    "inherited",
	"examples":        "examples",
	"details":         "details",
	"description":     "description",
	"notes":           "notes",
}

// structuredSections are table-like sections; stray column zero lines inside
// them are group headings or trailing notes rather than prose.
var structuredSections = map[string]bool{
	"usage":       true,
	"subcommands": true,
	"flags":       true,
	"inherited":   true,
	"examples":    true,
}

// groupHeadingMaxLen is the length under which a stray column zero line inside
// a structured section is treated as a group heading ("Core", "Auth",
// "Additional Commands:") and dropped.
const groupHeadingMaxLen = 24

var (
	subLineRe          = regexp.MustCompile(`^(\s{1,8})([a-z0-9][a-z0-9_-]*)(\s{2,}(\S.*))?\s*$`)
	aliasRe            = regexp.MustCompile(`\s*\((?:alias|aliases):\s*([^)]+)\)\s*$`)
	flagStartRe        = regexp.MustCompile(`^\s*(?:-[A-Za-z],\s*)?--[a-z0-9][a-z0-9-]*(?:\s|$)`)
	flagHeaderRe       = regexp.MustCompile(`^(?:-([A-Za-z]),\s+)?--([a-z0-9][a-z0-9-]*)(?:\s+<([A-Za-z0-9_]+)>)?\s*(.*)$`)
	renderCmdRe        = regexp.MustCompile(`^render\s+\S`)
	cmdDescRe          = regexp.MustCompile(`^(.*?)\s{2,}(\S.*)$`)
	titleVersionRe     = regexp.MustCompile(`\bv([0-9][0-9A-Za-z.+-]*)`)
	usagePlaceholderRe = regexp.MustCompile(`^\[([^\]\s]+)\]$|^<([^>\s]+)>$`)
)

// parseHelp structures one sanitized render help text.
func parseHelp(text string) *parsedHelp {
	p := &parsedHelp{}
	lines := strings.Split(text, "\n")
	i := 0
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	if i >= len(lines) {
		return p
	}
	p.Title = strings.TrimSpace(lines[i])
	i++

	buckets := map[string][]string{}
	cur := "description"
	seenHeading := false
	for ; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		atColumnZero := trimmed != "" && !strings.HasPrefix(line, " ")
		if atColumnZero {
			if kind, ok := renderSections[strings.ToLower(strings.TrimSuffix(trimmed, ":"))]; ok {
				cur = kind
				seenHeading = true
				continue
			}
			if seenHeading {
				if isCobraHelpNote(trimmed) || structuredSections[cur] {
					if len([]rune(trimmed)) <= groupHeadingMaxLen && !isCobraHelpNote(trimmed) {
						// A group heading such as "Core" or "Additional
						// Commands:"; not help content.
						continue
					}
					buckets["notes"] = append(buckets["notes"], line)
					continue
				}
			}
		}
		buckets[cur] = append(buckets[cur], line)
	}

	p.Description = joinParagraphs(buckets["description"])
	p.Details = joinParagraphs(buckets["details"])
	p.Notes = joinParagraphs(buckets["notes"])
	p.Usage = parseUsage(buckets["usage"])
	p.Subcommands = parseSubcommands(buckets["subcommands"])
	p.Flags = parseFlags(buckets["flags"])
	p.Inherited = parseFlags(buckets["inherited"])
	p.Examples = parseExamples(buckets["examples"])
	return p
}

// isCobraHelpNote reports whether a line is the trailing boilerplate pointing
// at "render <subcommand> --help" for more information.
func isCobraHelpNote(s string) bool {
	s = strings.TrimSuffix(s, ".")
	return strings.HasPrefix(s, `Use "`) && strings.HasSuffix(s, "for more information about a command")
}

// parseUsage collects the trimmed usage lines of a USAGE section.
func parseUsage(lines []string) []string {
	var out []string
	for _, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// parseSubcommands reads child command rows from a SUBCOMMANDS section. Lines
// at column zero are group headings and are skipped; "(alias: x)" suffixes are
// stripped from summaries and recorded as aliases.
func parseSubcommands(lines []string) []listing {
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
		if m := subLineRe.FindStringSubmatch(line); m != nil && strings.HasPrefix(line, " ") {
			flush()
			desc := ""
			if m[4] != "" {
				desc = collapseSpaces(m[4])
			}
			var aliases []string
			if am := aliasRe.FindStringSubmatch(desc); am != nil {
				desc = collapseSpaces(strings.TrimSuffix(desc, am[0]))
				for _, a := range strings.Split(am[1], ",") {
					if a = strings.TrimSpace(a); a != "" {
						aliases = append(aliases, a)
					}
				}
			}
			cur = &listing{Name: m[2], Summary: desc, Aliases: aliases}
			continue
		}
		if cur != nil {
			cur.Summary = joinText(cur.Summary, trimmed)
		}
	}
	flush()
	return out
}

// parseFlags reads option rows from one FLAGS style section. Entries are
// separated by blank lines; wrapped continuation lines are joined.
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
			flush()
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
			cur.raw = []string{rest}
			continue
		}
		if cur != nil {
			cur.raw = append(cur.raw, trimmed)
		}
	}
	flush()
	return out
}

// finalize joins wrapped lines and derives the flag type from its value
// placeholder. Flags without a placeholder are boolean switches.
func (f *parsedFlag) finalize() {
	f.Desc = collapseSpaces(strings.Join(f.raw, " "))
	if f.placeholder != "" {
		f.Type = strings.ToLower(f.placeholder)
	} else {
		f.Type = "boolean"
	}
	f.raw = nil
}

// parseExamples reads an EXAMPLES section: "# comment" lines describe the
// command line that follows.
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
		if renderCmdRe.MatchString(trimmed) {
			cmd, desc := splitInlineDesc(trimmed)
			out = append(out, spellbook.Example{Command: cmd, Description: joinText(comment, desc)})
			comment = ""
			continue
		}
		if len(out) > 0 {
			last := &out[len(out)-1]
			if strings.HasSuffix(last.Command, "\\") {
				// A wrapped command line continuing over a backslash.
				last.Command = collapseSpaces(strings.TrimSuffix(last.Command, "\\") + " " + trimmed)
				continue
			}
			last.Description = joinText(last.Description, trimmed)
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
