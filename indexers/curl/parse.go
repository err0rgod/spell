package curl

import (
	"regexp"
	"strings"

	"spell/internal/helptext"
	"spell/internal/spellbook"
)

// doc is the parsed form of the captured curl help text.
type doc struct {
	description []string         // version output and other prose
	synopsis    string           // first usage line
	usage       []string         // all usage lines
	flags       []spellbook.Flag // the full flat option list
}

var (
	// flagRe matches flag lines such as " -d, --data <data>   Post data".
	flagRe = regexp.MustCompile(`^ +(?:-(\S), )?--([A-Za-z0-9][A-Za-z0-9.-]*)(.*)$`)
	// headingRe matches category headings such as "http: HTTP and HTTPS
	// protocol". They carry no flags and are treated as plain text.
	headingRe = regexp.MustCompile(`^[a-z]+: \S`)
)

// parseHelp parses one sanitized curl help text. The fixture text starts with
// the version output, followed by the usage line and the flat option list of
// "curl --help all".
func parseHelp(text string) doc {
	var d doc
	sawFlag := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "Usage:") && line[0] != ' ' {
			synopsis := strings.TrimSpace(strings.TrimPrefix(trimmed, "Usage:"))
			d.usage = append(d.usage, synopsis)
			if d.synopsis == "" {
				d.synopsis = synopsis
			}
			continue
		}
		if headingRe.MatchString(line) {
			// Category headings are plain text, not flags.
			continue
		}
		if m := flagRe.FindStringSubmatch(line); m != nil {
			sawFlag = true
			parseFlagLine(&d, m)
			continue
		}
		if !sawFlag {
			// Version output precedes the option list.
			d.description = append(d.description, trimmed)
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			// A wrapped continuation of the previous flag description.
			if len(d.flags) > 0 {
				last := &d.flags[len(d.flags)-1]
				last.Description = joinDescription(last.Description, trimmed)
			}
		}
	}
	return d
}

// parseFlagLine converts one matched flag line into a spellbook.Flag. curl
// separates the description from the flag or placeholder with two or more
// spaces; placeholders such as <max request rate> may contain spaces.
func parseFlagLine(d *doc, m []string) {
	short := m[1]
	name := m[2]
	rest := m[3]
	lead := len(rest) - len(strings.TrimLeft(rest, " "))
	body := strings.TrimLeft(rest, " ")
	placeholder := ""
	description := ""
	if body != "" {
		if lead >= 2 {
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
	flag := spellbook.Flag{Name: name, Description: description}
	if short != "" && short != "-" && len([]rune(short)) == 1 {
		flag.Short = short
	}
	if placeholder != "" {
		flag.Type = strings.TrimSuffix(strings.TrimPrefix(placeholder, "<"), ">")
	} else {
		flag.Type = "bool"
	}
	d.flags = append(d.flags, flag)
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

// buildEntry converts the parsed help text into the single root entry.
func buildEntry(meta metaFile, path []string, d doc) spellbook.Entry {
	entry := spellbook.Entry{
		ID:       spellbook.NewID(toolID, path...),
		Tool:     toolID,
		Path:     path,
		Synopsis: d.synopsis,
		Usage:    d.usage,
		Flags:    dedupeFlags(d.flags),
		Args:     usageArgs(d.usage),
	}
	summary := docSummary(d)
	if len(path) == 0 && meta.Summary != "" {
		summary = meta.Summary
	}
	entry.Summary = summary
	entry.Explanation = docExplanation(d, summary)
	entry.Intent = rootIntent
	entry.Normalize()
	return entry
}

// docSummary returns the tool summary derived from the captured text.
func docSummary(d doc) string {
	if len(d.description) == 0 {
		return toolName
	}
	return helptext.FirstSentence(collapseSpaces(strings.Join(d.description, " ")))
}

// docExplanation builds the explanation from the captured version output.
func docExplanation(d doc, fallback string) string {
	text := collapseSpaces(strings.Join(d.description, " "))
	if text == "" {
		text = fallback
	}
	return truncateText(text, maxExplanation)
}

// collapseSpaces trims and collapses all whitespace runs to single spaces.
func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// truncateText shortens s to at most max runes and marks the cut.
func truncateText(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return strings.TrimSpace(string(runes[:max])) + "..."
}

// dedupeFlags drops repeated flag names, keeping the first occurrence.
func dedupeFlags(flags []spellbook.Flag) []spellbook.Flag {
	seen := make(map[string]bool, len(flags))
	out := make([]spellbook.Flag, 0, len(flags))
	for _, f := range flags {
		if seen[f.Name] {
			continue
		}
		seen[f.Name] = true
		out = append(out, f)
	}
	return out
}

// usageBoilerplate lists usage tokens that never describe positional
// arguments.
var usageBoilerplate = map[string]bool{
	"[options]":    true,
	"[OPTIONS]":    true,
	"[flags]":      true,
	"[options...]": true,
}

// usageArgs extracts positional arguments from usage lines. curl's usage line
// is "curl [options...] <url>", which yields the url argument.
func usageArgs(usage []string) []spellbook.Arg {
	var args []spellbook.Arg
	seen := map[string]bool{}
	for _, line := range usage {
		tokens := strings.Fields(line)
		i := 0
		for i < len(tokens) && isLowerWord(tokens[i]) {
			i++
		}
		for ; i < len(tokens); i++ {
			token := tokens[i]
			if usageBoilerplate[token] || strings.HasPrefix(token, "-") || token == "|" {
				continue
			}
			name, optional, variadic, ok := argToken(token)
			if !ok || seen[name] {
				continue
			}
			seen[name] = true
			args = append(args, spellbook.Arg{Name: name, Required: !optional, Variadic: variadic})
		}
	}
	return args
}

// argToken converts one usage token into a positional argument. It reports
// whether the token is a usable argument at all.
func argToken(token string) (name string, optional bool, variadic bool, ok bool) {
	body := token
	if strings.HasPrefix(body, "[") && strings.HasSuffix(body, "]") {
		optional = true
		body = body[1 : len(body)-1]
	}
	if strings.HasPrefix(body, "<") && strings.HasSuffix(body, ">") {
		body = body[1 : len(body)-1]
	}
	variadic = strings.HasSuffix(body, "...")
	body = strings.TrimSuffix(body, "...")
	if body == "" || strings.HasPrefix(body, "-") {
		return "", false, false, false
	}
	return body, optional, variadic, true
}

// isLowerWord reports whether a token is a lowercase word such as "curl".
func isLowerWord(token string) bool {
	if token == "" {
		return false
	}
	for _, r := range token {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return token[0] >= 'a' && token[0] <= 'z'
}
