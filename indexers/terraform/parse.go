package terraform

import (
	"regexp"
	"strings"

	"spell/internal/helptext"
	"spell/internal/spellbook"
)

// sectionKind classifies a captured help section.
type sectionKind int

const (
	sectionFlags sectionKind = iota
	sectionCommands
)

// helpSection is a parsed "Subcommands:", "Options:", or similar section.
type helpSection struct {
	kind     sectionKind
	commands []commandRef
	prose    []string
	flags    []spellbook.Flag
}

// commandRef is one subcommand listing line, for example "list  List resources".
type commandRef struct {
	name string
	desc string
}

// parsedHelp is the structured result of parsing one help page.
type parsedHelp struct {
	usage       []string
	description string
	sections    []helpSection
	children    []string
}

// builder accumulates a section while its lines are streamed in. The kind is
// decided from the heading when unambiguous, otherwise from the first body
// line, so sections such as "Usage help:" (flag list) and "Sub-commands:"
// (command list) both work.
type builder struct {
	decided  bool
	kind     sectionKind
	global   bool
	prose    []string
	flags    []spellbook.Flag
	commands []commandRef
	last     int
}

func (b *builder) decide(trimmed string) {
	if b.decided {
		return
	}
	b.decided = true
	if strings.HasPrefix(trimmed, "-") {
		b.kind = sectionFlags
	} else {
		b.kind = sectionCommands
	}
}

// parseHelp parses one sanitized terraform help page.
func parseHelp(text string) parsedHelp {
	var p parsedHelp
	lines := strings.Split(text, "\n")

	i := 0
	for ; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i], "Usage:") {
			continue
		}
		if rest := strings.TrimSpace(strings.TrimPrefix(lines[i], "Usage:")); rest != "" {
			p.usage = append(p.usage, rest)
		}
		i++
		for ; i < len(lines); i++ {
			trimmed := strings.TrimSpace(lines[i])
			if trimmed == "" {
				break
			}
			p.usage = append(p.usage, trimmed)
		}
		break
	}

	var desc []string
	var cur *builder
	flush := func() {
		if cur == nil {
			return
		}
		s := helpSection{kind: cur.kind, prose: cur.prose, flags: cur.flags, commands: cur.commands}
		p.sections = append(p.sections, s)
		for _, c := range cur.commands {
			p.children = append(p.children, c.name)
		}
		cur = nil
	}
	for ; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent == 0 && strings.HasSuffix(trimmed, ":") {
			flush()
			lower := strings.ToLower(trimmed)
			cur = &builder{
				last:   -1,
				global: strings.Contains(lower, "global"),
			}
			switch {
			case strings.Contains(lower, "option"):
				cur.kind, cur.decided = sectionFlags, true
			case strings.Contains(lower, "command"):
				cur.kind, cur.decided = sectionCommands, true
			}
			continue
		}
		if cur == nil {
			desc = append(desc, trimmed)
			continue
		}
		cur.decide(trimmed)
		if cur.kind == sectionCommands {
			if cr, ok := parseCommandRef(trimmed); ok {
				cur.commands = append(cur.commands, cr)
			}
			continue
		}
		if strings.HasPrefix(trimmed, "-") && indent <= 2 {
			if f, ok := parseFlagSpec(trimmed); ok {
				f.Global = cur.global
				cur.flags = append(cur.flags, f)
				cur.last = len(cur.flags) - 1
			}
			continue
		}
		if indent > 2 && cur.last >= 0 {
			cur.flags[cur.last].Description = joinDesc(cur.flags[cur.last].Description, trimmed)
			continue
		}
		cur.prose = append(cur.prose, trimmed)
	}
	flush()

	p.description = strings.Join(desc, "\n")
	return p
}

// parseCommandRef parses an indented subcommand listing line.
func parseCommandRef(trimmed string) (commandRef, bool) {
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return commandRef{}, false
	}
	name := fields[0]
	if !validCommandName(name) {
		return commandRef{}, false
	}
	return commandRef{name: name, desc: strings.Join(fields[1:], " ")}, true
}

var commandNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// validCommandName accepts lowercase terraform command tokens such as
// "apply" or "replace-provider" and rejects prose fragments.
func validCommandName(name string) bool {
	return commandNameRe.MatchString(name)
}

// parseFlagSpec parses a single-dash terraform flag specification such as
// "-var 'foo=bar'", "-refresh=false", or "-chdir=DIR". The flag token ends
// at the first whitespace run; a value hint is either attached with an
// equals sign or quoted right after the token. The remaining text after the
// hint becomes the initial flag description.
func parseFlagSpec(spec string) (spellbook.Flag, bool) {
	s := strings.TrimLeft(spec, " ")
	if !strings.HasPrefix(s, "-") || strings.HasPrefix(s, "--") {
		return spellbook.Flag{}, false
	}
	body := s[1:]
	end := strings.IndexAny(body, " \t")
	if end < 0 {
		end = len(body)
	}
	token := body[:end]
	rest := body[end:]
	name := token
	if eq := strings.IndexByte(token, '='); eq > 0 {
		name = token[:eq]
	}
	if name == "" || strings.HasPrefix(name, "-") {
		return spellbook.Flag{}, false
	}
	f := spellbook.Flag{Name: name, SingleDash: true}
	if eq := strings.IndexByte(token, '='); eq > 0 && eq < len(token)-1 {
		f.Type = hintType(token[eq+1:])
		f.Description = strings.TrimSpace(rest)
	} else if len(rest) >= 2 && rest[0] == ' ' && (rest[1] == '\'' || rest[1] == '"') {
		// A quoted hint demonstrates a string value; the description starts
		// after the closing quote.
		f.Type = "string"
		f.Description = strings.TrimSpace(afterQuotedHint(rest))
	} else {
		f.Description = strings.TrimSpace(rest)
	}
	return f, true
}

// afterQuotedHint returns the text after the quoted value hint at the start
// of rest, or the whole remainder when no closing quote is found.
func afterQuotedHint(rest string) string {
	quote := rest[1]
	if close := strings.IndexByte(rest[2:], quote); close >= 0 {
		return rest[2+close+1:]
	}
	return rest
}

// hintType maps a terraform value hint to a flag type. Quoted hints such as
// 'foo=bar' demonstrate a string assignment; true/false hints are booleans;
// other hints are the documented placeholder, such as DIR or 0s.
func hintType(hint string) string {
	if len(hint) >= 2 && (hint[0] == '\'' || hint[0] == '"') && hint[len(hint)-1] == hint[0] {
		return "string"
	}
	switch hint {
	case "true", "false":
		return "bool"
	}
	return hint
}

// joinDesc appends a wrapped description line with normalized spacing.
func joinDesc(desc, line string) string {
	line = strings.TrimSpace(line)
	if desc == "" {
		return line
	}
	return desc + " " + line
}

// buildEntry converts one parsed help page into a spellbook entry.
func buildEntry(path []string, text string) spellbook.Entry {
	p := parseHelp(text)

	summary := firstSentence(p.description)
	if len(path) == 0 {
		summary = toolSummary
	}
	if summary == "" {
		summary = humanizePath(path)
	}

	var prose []string
	for _, s := range p.sections {
		prose = append(prose, s.prose...)
	}
	explanation := p.description
	if len(prose) > 0 {
		explanation = strings.TrimSpace(explanation + "\n" + strings.Join(prose, " "))
	}
	explanation = truncateText(explanation, maxExplanation)
	if explanation == "" {
		explanation = summary
	}

	var flags []spellbook.Flag
	seen := make(map[string]bool)
	for _, s := range p.sections {
		for _, f := range s.flags {
			if seen[f.Name] {
				continue
			}
			seen[f.Name] = true
			flags = append(flags, f)
		}
	}

	entry := spellbook.Entry{
		ID:          spellbook.NewID(ToolID, path...),
		Tool:        ToolID,
		Path:        path,
		Summary:     summary,
		Intent:      intentFor(path),
		Explanation: explanation,
		Synopsis:    synopsisOf(p.usage),
		Usage:       p.usage,
		Args:        argsFromUsage(p.usage, path),
		Flags:       flags,
		RiskHints:   riskHintsFor(path),
	}
	entry.Normalize()
	return entry
}

// synopsisOf returns the first usage line, if any.
func synopsisOf(usage []string) string {
	if len(usage) == 0 {
		return ""
	}
	return usage[0]
}

// intentFor derives search keywords from the command path plus the shared
// synonym groups documented in docs/adding-a-tool.md.
func intentFor(path []string) string {
	words := make([]string, 0, len(path)+4)
	seen := make(map[string]bool)
	add := func(w string) {
		w = strings.ToLower(strings.TrimSpace(w))
		if w == "" || seen[w] {
			return
		}
		seen[w] = true
		words = append(words, w)
	}
	for _, p := range path {
		add(p)
	}
	for _, group := range intentGroups {
		match := false
		for _, w := range strings.Fields(group) {
			if seen[w] {
				match = true
				break
			}
		}
		if match {
			for _, w := range strings.Fields(group) {
				add(w)
			}
		}
	}
	return strings.Join(words, " ")
}

// intentGroups maps path words to search synonyms.
var intentGroups = []string{
	"delete remove destroy terminate purge deprovision teardown",
	"list show get describe",
	"create new add",
	"update edit modify",
	"deploy publish release",
	"logs",
	"exec run",
	"config",
	"secrets",
	"network dns",
	"plan preview",
	"apply",
	"scale",
	"sync",
}

// riskVerbs are command path words that make the runner ask for extra
// confirmation.
var riskVerbs = map[string]bool{
	"delete":      true,
	"destroy":     true,
	"remove":      true,
	"purge":       true,
	"uninstall":   true,
	"rm":          true,
	"prune":       true,
	"teardown":    true,
	"deprovision": true,
	"revoke":      true,
}

// riskHintsFor reports the destructive hint for dangerous command verbs.
func riskHintsFor(path []string) []string {
	for _, p := range path {
		if riskVerbs[strings.ToLower(p)] {
			return []string{"destructive"}
		}
	}
	return nil
}

// firstSentence returns the first full sentence of s on one line.
func firstSentence(s string) string {
	s = helptext.Sanitize(s)
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		switch runes[i] {
		case '.', '!', '?':
			if i+1 >= len(runes) || runes[i+1] == ' ' {
				if i >= 12 {
					return strings.TrimSpace(string(runes[:i+1]))
				}
			}
		}
	}
	if len(runes) > 160 {
		return strings.TrimSpace(string(runes[:157])) + "..."
	}
	return s
}

// truncateText cuts s to max runes at a word boundary.
func truncateText(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return strings.TrimSpace(s)
	}
	cut := runes[:max]
	for i := len(cut) - 1; i > max-40 && i > 0; i-- {
		if cut[i] == ' ' {
			cut = cut[:i]
			break
		}
	}
	return strings.TrimSpace(string(cut)) + " ..."
}

// humanizePath builds a readable summary from the command path when the
// source provides no description.
func humanizePath(path []string) string {
	joined := strings.ReplaceAll(strings.Join(path, " "), "_", " ")
	if joined == "" {
		return toolName
	}
	runes := []rune(joined)
	return strings.ToUpper(string(runes[0])) + string(runes[1:])
}

// argsFromUsage parses positional arguments from the first usage line,
// skipping bracketed option groups and the command path itself.
func argsFromUsage(usage []string, path []string) []spellbook.Arg {
	if len(usage) == 0 {
		return nil
	}
	line := strings.ReplaceAll(usage[0], "[global options]", "")
	fields := strings.Fields(line)
	idx := 0
	for idx < len(fields) && fields[idx] == toolName {
		idx++
	}
	pi := 0
	for idx < len(fields) && pi < len(path) && fields[idx] == path[pi] {
		idx++
		pi++
	}
	rest := fields[idx:]
	if len(rest) == 0 {
		return nil
	}
	variadicTail := rest[len(rest)-1] == "..."
	if variadicTail {
		rest = rest[:len(rest)-1]
	}
	var args []spellbook.Arg
	seen := make(map[string]bool)
	for _, tok := range rest {
		switch tok {
		case "[options]", "[flags]", "[command]", "[commands]", "<subcommand>", "<command>":
			continue
		}
		name := tok
		required := true
		variadic := false
		if strings.HasPrefix(name, "[") && strings.HasSuffix(name, "]") {
			required = false
			name = name[1 : len(name)-1]
		} else if strings.HasPrefix(name, "<") && strings.HasSuffix(name, ">") {
			name = name[1 : len(name)-1]
		}
		if strings.HasSuffix(name, "...") {
			variadic = true
			name = strings.TrimSuffix(name, "...")
		}
		if name == "" || strings.HasPrefix(name, "-") || seen[name] {
			continue
		}
		seen[name] = true
		args = append(args, spellbook.Arg{Name: name, Required: required, Variadic: variadic})
	}
	if variadicTail && len(args) > 0 {
		args[len(args)-1].Variadic = true
	}
	return args
}
