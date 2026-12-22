package rclone

import (
	"regexp"
	"strings"

	"spell/internal/helptext"
	"spell/internal/spellbook"
)

// maxExplanationChars bounds the entry explanation length.
const maxExplanationChars = 2000

// sectionMode is the parser state for the current help section.
type sectionMode int

const (
	sectionNone sectionMode = iota
	sectionUsage
	sectionAliases
	sectionExamples
	sectionCommands
	sectionFlags
	sectionSkip
	sectionDone
)

// commandRef is one command listing line, for example "install  install a chart".
type commandRef struct {
	name string
	desc string
}

// doc is the parsed structure of one captured help page.
type doc struct {
	long     string
	usage    []string
	aliases  []string
	examples []spellbook.Example
	commands []commandRef
	flags    []spellbook.Flag
}

// parseDoc parses one sanitized Cobra help page into its description, usage
// lines, aliases, examples, command list, and flag sections.
func parseDoc(text string) doc {
	lines := strings.Split(text, "\n")
	var d doc
	var long []string
	mode := sectionNone
	inLong := true
	var curCommands []commandRef
	var curFlags []spellbook.Flag
	var curGlobal bool
	var aliases []string
	var examples []spellbook.Example
	var ex exampleBuilder

	flush := func() {
		if len(curCommands) > 0 {
			d.commands = append(d.commands, curCommands...)
			curCommands = nil
		}
		if len(curFlags) > 0 {
			// Lift default annotations after wrapped description lines are
			// joined, because Cobra may split the annotation across lines.
			for i := range curFlags {
				curFlags[i].Description, curFlags[i].Default = cleanFlagDesc(curFlags[i].Description)
			}
			d.flags = append(d.flags, curFlags...)
			curFlags = nil
		}
		ex.flush(&examples)
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if inLong {
			if strings.EqualFold(trimmed, "Usage:") {
				inLong = false
				mode = sectionUsage
			} else {
				long = append(long, line)
			}
			continue
		}
		if trimmed == "" {
			continue
		}
		if m, global, ok := classifyHeading(trimmed); ok {
			flush()
			mode = m
			curGlobal = global
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent == 0 {
			// Cobra footer lines and other unindented noise end the current
			// section; helm has no unindented group headings.
			mode = sectionDone
			continue
		}
		switch mode {
		case sectionUsage:
			d.usage = append(d.usage, trimmed)
		case sectionAliases:
			aliases = append(aliases, splitAliases(trimmed)...)
		case sectionExamples:
			ex.add(&examples, trimmed, indent)
		case sectionCommands:
			if cr, ok := parseCommandRef(trimmed); ok {
				curCommands = append(curCommands, cr)
			}
		case sectionFlags:
			if f, ok := parseFlagLine(line); ok {
				f.Global = curGlobal
				curFlags = append(curFlags, f)
			} else if strings.HasPrefix(trimmed, "... ") {
				// Truncation notice, for example "... and 25 more parameters".
			} else if len(curFlags) > 0 {
				i := len(curFlags) - 1
				curFlags[i].Description = joinDesc(curFlags[i].Description, trimmed)
			}
		}
	}
	flush()

	d.long = strings.TrimSpace(strings.Join(long, "\n"))
	d.aliases = aliases
	d.examples = append(d.examples, examples...)
	d.examples = append(d.examples, shFenceExamples(d.long)...)
	return d
}

// parseGlobalFlagGroups parses the "rclone help flags" reference, which
// lists global flags under named group headings. Every flag is inherited by
// subcommands and is therefore marked Global.
func parseGlobalFlagGroups(text string) []spellbook.Flag {
	var flags []spellbook.Flag
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "Use \"") {
			continue
		}
		f, ok := parseFlagLine(line)
		if !ok {
			continue
		}
		f.Description, f.Default = cleanFlagDesc(f.Description)
		f.Global = true
		flags = append(flags, f)
	}
	return flags
}

var shFenceRe = regexp.MustCompile("(?s)```sh\\n(.*?)```")

// shFenceExamples extracts example commands from shell code fences in the
// long description, the rclone documentation convention.
func shFenceExamples(long string) []spellbook.Example {
	var out []spellbook.Example
	for _, m := range shFenceRe.FindAllStringSubmatch(long, -1) {
		for _, line := range strings.Split(m[1], "\n") {
			cmd := strings.TrimSpace(line)
			if strings.HasPrefix(cmd, toolName+" ") {
				out = append(out, spellbook.Example{Command: cmd})
			}
		}
	}
	return out
}

// exampleBuilder assembles wrapped example lines into single example
// commands. Lines at the base indent start a new example; deeper lines are
// continuations of a wrapped or shell escaped line.
type exampleBuilder struct {
	open  bool
	base  int
	lines []string
}

// add accumulates one example line, emitting the previous example when a new
// example starts at the base indent.
func (b *exampleBuilder) add(out *[]spellbook.Example, trimmed string, indent int) {
	if !b.open {
		b.open = true
		b.base = indent
		b.lines = []string{trimmed}
		return
	}
	if indent <= b.base {
		b.emit(out)
		b.open = true
		b.base = indent
		b.lines = []string{trimmed}
		return
	}
	b.lines = append(b.lines, trimmed)
}

// emit converts the accumulated lines into one example entry.
func (b *exampleBuilder) emit(out *[]spellbook.Example) {
	if !b.open {
		return
	}
	var parts []string
	for _, l := range b.lines {
		l = strings.TrimSuffix(strings.TrimSpace(l), "\\")
		l = strings.TrimPrefix(strings.TrimSpace(l), "$ ")
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		parts = append(parts, l)
	}
	if len(parts) > 0 {
		*out = append(*out, spellbook.Example{Command: strings.Join(parts, " ")})
	}
	b.open = false
	b.lines = nil
}

// flush emits any example still being accumulated.
func (b *exampleBuilder) flush(out *[]spellbook.Example) {
	b.emit(out)
}

// classifyHeading recognizes Cobra section headings. It returns the new
// section mode and whether the section holds global (inherited) flags.
func classifyHeading(trimmed string) (sectionMode, bool, bool) {
	lower := strings.ToLower(trimmed)
	if !strings.HasSuffix(trimmed, ":") {
		return 0, false, false
	}
	switch {
	case lower == "usage:":
		return sectionUsage, false, true
	case lower == "aliases:" || lower == "alias:":
		return sectionAliases, false, true
	case lower == "examples:" || lower == "example:":
		return sectionExamples, false, true
	case lower == "flags:" || lower == "options:" || lower == "additional flags:":
		return sectionFlags, false, true
	case lower == "global flags:" || lower == "global options:":
		return sectionFlags, true, true
	case strings.Contains(lower, "flag group"):
		// rclone organizes inherited flags into named groups such as
		// "Flags for anything which can copy a file (flag group Copy):".
		return sectionFlags, true, true
	case strings.Contains(lower, "command") || strings.Contains(lower, "operation"):
		return sectionCommands, false, true
	}
	return 0, false, false
}

var commandNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)

// parseCommandRef parses an indented command listing line.
func parseCommandRef(trimmed string) (commandRef, bool) {
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return commandRef{}, false
	}
	name := fields[0]
	if !commandNameRe.MatchString(name) {
		return commandRef{}, false
	}
	return commandRef{name: name, desc: strings.Join(fields[1:], " ")}, true
}

// parseFlagLine parses one Cobra flag line. Long flags are spelled with two
// dashes and an optional single-character short alias. Value types, when
// present, follow the flag name with a single space and are separated from
// the description by an alignment gap of two or more spaces. Bool flags have
// no type token, so the description starts after the alignment gap.
func parseFlagLine(line string) (spellbook.Flag, bool) {
	s := strings.TrimLeft(line, " ")
	if !strings.HasPrefix(s, "-") || strings.HasPrefix(s, "---") {
		return spellbook.Flag{}, false
	}
	short := ""
	body := s
	if len(s) >= 4 && s[0] == '-' && s[1] != '-' && s[2] == ',' && s[3] == ' ' {
		short = string(s[1])
		body = strings.TrimSpace(s[4:])
	}
	if !strings.HasPrefix(body, "--") {
		return spellbook.Flag{}, false
	}
	rest := body[2:]
	nameEnd := strings.IndexAny(rest, " \t")
	var name, after string
	if nameEnd < 0 {
		name, after = rest, ""
	} else {
		name, after = rest[:nameEnd], rest[nameEnd:]
	}
	if name == "" || strings.ContainsAny(name, " \t") {
		return spellbook.Flag{}, false
	}
	f := spellbook.Flag{Name: name, Short: short}
	content := strings.TrimLeft(after, " ")
	if content == "" {
		return f, true
	}
	gap := len(after) - len(content)
	if gap >= 2 {
		// Bool style flag: the description starts after the alignment gap.
		f.Description = strings.TrimSpace(content)
		return f, true
	}
	// Single space after the name: the next token is the value type.
	typeTok := content
	rest2 := ""
	if sp := strings.IndexAny(content, " \t"); sp >= 0 {
		typeTok, rest2 = content[:sp], content[sp:]
	}
	f.Type = normalizeFlagType(typeTok)
	f.Description = strings.TrimSpace(strings.TrimLeft(rest2, " "))
	return f, true
}

// normalizeFlagType cleans a Cobra value type token such as
// "string[=\"unset\"]", "<string>", or "stringToString".
func normalizeFlagType(tok string) string {
	if i := strings.Index(tok, "[="); i >= 0 {
		tok = tok[:i]
	}
	tok = strings.TrimSuffix(tok, "]")
	if strings.HasPrefix(tok, "<") && strings.HasSuffix(tok, ">") {
		tok = tok[1 : len(tok)-1]
	}
	return tok
}

var cobraDefaultRe = regexp.MustCompile(`\(default ("([^"]*)"|([^)\s]+))\)`)

// cleanFlagDesc trims a flag description and lifts a trailing Cobra default
// annotation out of the text. Defaults that embed machine specific paths are
// dropped so committed fixtures stay portable. It returns the cleaned
// description and the default value.
func cleanFlagDesc(desc string) (string, string) {
	desc = strings.TrimSpace(desc)
	matches := cobraDefaultRe.FindAllStringSubmatch(desc, -1)
	if matches == nil {
		return desc, ""
	}
	m := matches[len(matches)-1]
	value := m[2]
	if value == "" {
		value = m[3]
	}
	idx := strings.LastIndex(desc, m[0])
	desc = strings.TrimSpace(desc[:idx] + desc[idx+len(m[0]):])
	// Defaults that embed a filesystem path depend on the capturing machine,
	// so they are dropped to keep the fixtures portable.
	if strings.ContainsAny(value, `\/`) {
		return desc, ""
	}
	return desc, value
}

// splitAliases splits an Aliases section line such as "inst, ini" into
// individual alias tokens.
func splitAliases(line string) []string {
	var out []string
	for _, part := range strings.Split(line, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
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
func buildEntry(path []string, d doc) spellbook.Entry {
	summary := firstSentence(d.long)
	if len(path) == 0 {
		summary = toolSummary
	}
	if summary == "" {
		summary = humanizePath(path)
	}
	explanation := truncateText(d.long, maxExplanationChars)
	if explanation == "" {
		explanation = summary
	}

	entry := spellbook.Entry{
		ID:          spellbook.NewID(ToolID, path...),
		Tool:        ToolID,
		Path:        path,
		Summary:     summary,
		Intent:      intentFor(path, d.aliases),
		Explanation: explanation,
		Synopsis:    synopsisOf(d.usage),
		Usage:       d.usage,
		Args:        argsFromUsage(d.usage, path),
		Flags:       entryFlags(path, d.flags),
		Examples:    d.examples,
		RiskHints:   riskHintsFor(path),
	}
	entry.Normalize()
	return entry
}

// entryFlags deduplicates flags and marks every flag of the root command as
// global, because root flags are inherited by every subcommand.
func entryFlags(path []string, flags []spellbook.Flag) []spellbook.Flag {
	if len(path) == 0 {
		for i := range flags {
			flags[i].Global = true
		}
	}
	return dedupeFlags(flags)
}

// dedupeFlags keeps the first occurrence of each flag name.
func dedupeFlags(flags []spellbook.Flag) []spellbook.Flag {
	seen := make(map[string]bool)
	var out []spellbook.Flag
	for _, f := range flags {
		if f.Name == "" || seen[f.Name] {
			continue
		}
		seen[f.Name] = true
		out = append(out, f)
	}
	return out
}

// synopsisOf returns the first usage line, if any.
func synopsisOf(usage []string) string {
	if len(usage) == 0 {
		return ""
	}
	return usage[0]
}

// intentFor derives search keywords from the command path, documented
// aliases, and the shared synonym groups documented in docs/adding-a-tool.md.
func intentFor(path []string, aliases []string) string {
	words := make([]string, 0, len(path)+len(aliases)+4)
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
	for _, a := range aliases {
		add(a)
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
// confirmation. rclone adds its removal verbs to the shared set.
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
	"rmdir":       true,
	"rmdirs":      true,
	"deletefile":  true,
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
	fields := strings.Fields(usage[0])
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
