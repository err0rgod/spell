package git

import (
	"strings"
	"unicode"

	"spell/internal/spellbook"
)

// parsedHelp holds the structured pieces extracted from one captured help
// text.
type parsedHelp struct {
	// Usage holds logical usage lines, one per documented alternative,
	// unwrapped and with the "usage:" and "or:" prefixes removed.
	Usage []string
	// Synopsis is the first usage line, if any.
	Synopsis string
	// Flags holds the options listed after the usage block, in source order.
	Flags []spellbook.Flag
}

// parseHelp extracts usage lines and options from one captured help text.
// The rules match git's parse_options help layout:
//
//   - usage alternatives start with "usage:" or "or:" and may wrap onto
//     indented continuation lines
//   - option lines start with "-" at the option indent; the description
//     follows after two or more spaces, or on deeper indented continuation
//     lines
//   - group headings such as "Commit message options" are plain text and are
//     never parsed as options
//
// Tools that print nonstandard help (git lfs, git credential-manager) still
// parse without errors; fields they do not provide stay empty.
func parseHelp(text string) parsedHelp {
	lines := strings.Split(text, "\n")
	var p parsedHelp
	idx := usageStart(lines)
	if idx < len(lines) {
		idx = collectUsage(lines, idx, &p)
	} else {
		// No "usage:" block. The flag scan must still see the whole text,
		// because tools such as git send-email print synopses and options
		// without the standard prefixes.
		idx = 0
	}
	if len(p.Usage) == 0 {
		p.Usage = fallbackUsage(lines)
	}
	p.Flags = collectFlags(lines[idx:])
	if len(p.Usage) > 0 {
		p.Synopsis = p.Usage[0]
	}
	return p
}

// usageStart returns the index of the first line that begins a usage block,
// or len(lines) when the text has none.
func usageStart(lines []string) int {
	for i, raw := range lines {
		if hasUsagePrefix(raw) {
			return i
		}
	}
	return len(lines)
}

// hasUsagePrefix reports whether a line starts a usage alternative. The match
// is case insensitive because some external helpers print "Usage:".
func hasUsagePrefix(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)
	return strings.HasPrefix(lower, "usage:")
}

// collectUsage consumes the usage block starting at lines[start] and appends
// one normalized logical line per documented alternative to p.Usage. It
// returns the index of the first line that was not consumed.
func collectUsage(lines []string, start int, p *parsedHelp) int {
	cur := ""
	open := false
	// blockStyle marks usage blocks whose alternatives each start on their
	// own indented line, as printed by git credential-manager.
	blockStyle := false
	flush := func() {
		if open && strings.TrimSpace(cur) != "" {
			p.Usage = append(p.Usage, normalizeUsageLine(cur))
		}
		cur = ""
		open = false
		blockStyle = false
	}
	i := start
	for ; i < len(lines); i++ {
		raw := lines[i]
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			if open {
				flush()
				return i + 1
			}
			continue
		}
		lower := strings.ToLower(trimmed)
		switch {
		case strings.HasPrefix(lower, "usage:"):
			flush()
			rest := strings.TrimSpace(trimmed[len("usage:"):])
			cur = rest
			open = true
			blockStyle = rest == ""
		case open && strings.HasPrefix(lower, "or:"):
			flush()
			cur = strings.TrimSpace(trimmed[len("or:"):])
			open = true
		case open && !strings.HasPrefix(trimmed, "-") && isIndented(raw):
			if blockStyle {
				flush()
				cur = trimmed
				open = true
			} else {
				cur = joinSpaced(cur, trimmed)
			}
		case open:
			// Any other line ends the usage block. The caller reprocesses it.
			flush()
			return i
		}
	}
	flush()
	return i
}

// fallbackUsage recovers usage lines for tools that print command synopses
// without the "usage:" prefix, such as git send-email. Only leading lines
// that look like a command synopsis qualify.
func fallbackUsage(lines []string) []string {
	var out []string
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			break
		}
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "git ") || strings.HasPrefix(lower, "git-") {
			out = append(out, normalizeUsageLine(trimmed))
		}
	}
	return out
}

// normalizeUsageLine collapses all whitespace runs so wrapped usage lines
// become single deterministic strings.
func normalizeUsageLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// isIndented reports whether a line starts with whitespace.
func isIndented(raw string) bool {
	trimmed := strings.TrimLeft(raw, " ")
	return len(trimmed) < len(raw)
}

// joinSpaced joins two fragments with exactly one space.
func joinSpaced(a, b string) string {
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

// collectFlags parses option lines from the remainder of a help text. A flag
// line starts with "-" at the option indent; its description either follows
// on the same line after two or more spaces, or on subsequent lines indented
// deeper than the flag line. Blank lines and group headings end a
// description. Duplicate options keep only their first occurrence so the
// result always satisfies Entry.Validate.
func collectFlags(lines []string) []spellbook.Flag {
	var flags []spellbook.Flag
	seen := make(map[string]bool)
	pending := -1
	pendingIndent := 0
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			pending = -1
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " "))
		if pending >= 0 && indent > pendingIndent {
			flags[pending].Description = joinSpaced(flags[pending].Description, trimmed)
			continue
		}
		if !strings.HasPrefix(trimmed, "-") {
			// Group headings and other prose are text, not options.
			pending = -1
			continue
		}
		spec, desc := splitFlagLine(trimmed)
		f, ok := parseFlagSpec(spec)
		if !ok {
			pending = -1
			continue
		}
		f.Description = joinSpaced(f.Description, desc)
		if seen[f.Name] {
			pending = -1
			continue
		}
		seen[f.Name] = true
		flags = append(flags, f)
		pending = len(flags) - 1
		pendingIndent = indent
	}
	return flags
}

// splitFlagLine splits a trimmed option line into the option specification
// and the description that follows the standard two-space gutter. When no
// gutter exists the whole line is the specification.
func splitFlagLine(trimmed string) (spec string, desc string) {
	for i := 0; i+1 < len(trimmed); i++ {
		if trimmed[i] == ' ' && trimmed[i+1] == ' ' {
			return strings.TrimSpace(trimmed[:i]), strings.TrimSpace(trimmed[i+1:])
		}
	}
	return trimmed, ""
}

// shortOnlyAliases maps short-only option letters to git's canonical long
// option name so entries keep meaningful flag names instead of bare letters.
var shortOnlyAliases = map[string]string{
	"S": "gpg-sign",
}

// parseFlagSpec parses one option specification such as "-q, --[no-]quiet",
// "--[no-]author <author>", "--fixup [(amend|reword):]commit", or
// "-S[<keyid>]" into a Flag. The value placeholder becomes the flag Type with
// brackets stripped; boolean options keep an empty Type. It returns false
// when the specification yields no usable flag.
func parseFlagSpec(spec string) (spellbook.Flag, bool) {
	var f spellbook.Flag
	var shortVal string
	hasLong := false
	for _, tok := range splitTokens(spec) {
		switch {
		case strings.HasPrefix(tok, "--"):
			name, rest := splitLongToken(strings.TrimPrefix(tok, "--"))
			if name == "" {
				continue
			}
			f.Name = name
			applyValueOrText(&f, rest)
			hasLong = true
		case strings.HasPrefix(tok, "-") && len(tok) > 1:
			f.Short = tok[1:2]
			shortVal = strings.TrimSpace(tok[2:])
		}
	}
	if !hasLong {
		if f.Short == "" {
			return f, false
		}
		f.Name = shortOnlyName(f.Short)
		applyValueOrText(&f, shortVal)
	}
	if !hasNameChar(f.Name) {
		// Reject separators and decoration such as dashed table underlines.
		return f, false
	}
	if f.Name == "" {
		return f, false
	}
	return f, true
}

// hasNameChar reports whether s contains at least one letter or digit, which
// separates real option names from decorative separator lines.
func hasNameChar(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// applyValueOrText assigns the value placeholder as the flag Type and any
// trailing prose as the description, for example "<mode> how to strip spaces"
// becomes Type "mode" and Description "how to strip spaces". Plain prose
// without a placeholder, as printed by git update-git-for-windows, becomes
// the description.
func applyValueOrText(f *spellbook.Flag, rest string) {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return
	}
	if value, desc, ok := splitPlaceholder(rest); ok {
		f.Type = cleanValueType(value)
		f.Description = joinSpaced(f.Description, desc)
		return
	}
	if isPlaceholder(rest) {
		f.Type = cleanValueType(rest)
		return
	}
	f.Description = joinSpaced(f.Description, rest)
}

// splitPlaceholder splits a leading placeholder such as "<mode>" or
// "[=<date>]" from a description that follows it after whitespace. The
// placeholder is balanced by bracket depth, so nested groups like
// "-w[<w>[,<i1>[,<i2>]]]" and repeated placeholders inside a description
// such as "--revision=<rev> clone single revision <rev>" are handled. The
// trailing text counts as a description only when whitespace separates it
// from the placeholder, so "[(amend|reword):]commit" stays one placeholder.
func splitPlaceholder(rest string) (value, desc string, ok bool) {
	if !isPlaceholder(rest) {
		return "", "", false
	}
	depth := 0
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case '[', '(', '<':
			depth++
		case ']', ')', '>':
			depth--
			if depth == 0 {
				tail := rest[i+1:]
				if tail == "" || tail[0] != ' ' {
					return "", "", false
				}
				return rest[:i+1], strings.TrimSpace(tail), true
			}
		}
	}
	return "", "", false
}

// isPlaceholder reports whether s looks like an argument placeholder rather
// than prose.
func isPlaceholder(s string) bool {
	return strings.HasPrefix(s, "<") || strings.HasPrefix(s, "[") || strings.HasPrefix(s, "(")
}

// shortOnlyName resolves the canonical name for an option that is only
// documented with a short form.
func shortOnlyName(short string) string {
	if name, ok := shortOnlyAliases[short]; ok {
		return name
	}
	return short
}

// splitTokens splits an option specification on commas that sit outside any
// bracket, parenthesis, or placeholder so values like "<a|b>" stay intact.
func splitTokens(spec string) []string {
	var out []string
	depth := 0
	start := 0
	for i, r := range spec {
		switch r {
		case '<', '(', '[':
			depth++
		case '>', ')', ']':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(spec[start:i]))
				start = i + 1
			}
		}
	}
	out = append(out, strings.TrimSpace(spec[start:]))
	return out
}

// splitLongToken splits the body of a long option token into the option name
// and the remainder (value placeholder or description). The "[no-]" marker
// used by git's negatable options is stripped from the name.
func splitLongToken(body string) (name string, rest string) {
	body = strings.TrimSpace(body)
	if strings.HasPrefix(body, "[no-]") {
		body = body[len("[no-]"):]
	}
	depth := 0
	for i, r := range body {
		switch r {
		case '<', '(':
			depth++
		case ']', ')':
			if depth > 0 {
				depth--
			}
		case '[':
			// A bracket that opens an optional value placeholder separates
			// the name from the value, for example "gpg-sign[=<key-id>]".
			if depth == 0 {
				return strings.TrimSpace(body[:i]), strings.TrimSpace(body[i:])
			}
			depth++
		case ' ', '=':
			if depth == 0 {
				return strings.TrimSpace(body[:i]), strings.TrimSpace(body[i+1:])
			}
		}
	}
	return body, ""
}

// cleanValueType strips bracket, equality, and placeholder decorations from a
// value specification, leaving the placeholder name. For example
// "[=<key-id>]" becomes "key-id" and "[(amend|reword):]commit" becomes
// "commit".
func cleanValueType(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if strings.HasPrefix(v, "[") {
		if i := strings.LastIndexByte(v, ']'); i >= 0 {
			if rest := strings.TrimSpace(v[i+1:]); rest != "" {
				v = rest
			}
		}
	}
	var b strings.Builder
	for _, r := range v {
		switch r {
		case '<', '>', '[', ']', '(', ')', '=':
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}
