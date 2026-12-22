package docker

import (
	"strings"

	"spell/internal/helptext"
	"spell/internal/spellbook"
)

// buildEntry converts one parsed help document into a spellbook entry. The
// listed parameter carries the summary printed for this command in its parent
// help text and is used when the command help has no usable prose summary.
// plugin marks commands whose parent listing flagged them as CLI plugins.
func buildEntry(meta metaFile, path []string, d doc, listed string, plugin bool) spellbook.Entry {
	entry := spellbook.Entry{
		ID:       spellbook.NewID(toolID, path...),
		Tool:     toolID,
		Path:     path,
		Synopsis: d.synopsis,
		Usage:    d.usage,
		Flags:    dedupeFlags(d.flags),
		Examples: d.examples,
		Args:     usageArgs(d.usage),
	}
	summary := pickSummary(docSummary(d, path), listed)
	if len(path) == 0 && meta.Summary != "" {
		summary = meta.Summary
	}
	entry.Summary = summary
	entry.Explanation = docExplanation(d, summary)
	entry.Intent = intentFor(path, d.aliases...)
	if len(path) == 0 && rootIntent != "" {
		entry.Intent = appendIntentWords(entry.Intent, rootIntent)
	}
	if plugin {
		entry.Intent = appendIntentWords(entry.Intent, "plugin")
	}
	entry.RiskHints = riskHints(path)
	entry.Normalize()
	return entry
}

// docSummary derives the entry summary from the first paragraph of the help
// description, falling back to a humanized command path.
func docSummary(d doc, path []string) string {
	first := firstParagraph(d.description)
	if s := helptext.FirstSentence(collapseSpaces(strings.Join(first, " "))); s != "" {
		return s
	}
	if h := humanizePath(path); h != "" {
		return h
	}
	return toolName
}

// docExplanation joins the description prose into one normalized paragraph,
// truncated to maxExplanation runes. Empty fragments from filtered
// boilerplate lines are skipped.
func docExplanation(d doc, fallback string) string {
	parts := make([]string, 0, len(d.description))
	for _, line := range d.description {
		if line != "" {
			parts = append(parts, line)
		}
	}
	text := collapseSpaces(strings.Join(parts, " "))
	if text == "" {
		text = fallback
	}
	return truncateText(text, maxExplanation)
}

// pickSummary prefers the parent listed summary when the derived summary is
// empty or degenerates into a command invocation rather than prose.
func pickSummary(derived, listed string) string {
	derived = strings.TrimSpace(derived)
	if listed != "" && (derived == "" || strings.HasPrefix(strings.ToLower(derived), toolName)) {
		return listed
	}
	return derived
}

// firstParagraph returns the lines of the first non-empty paragraph.
func firstParagraph(lines []string) []string {
	var out []string
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			break
		}
		out = append(out, line)
	}
	return out
}

// humanizePath builds a readable fallback summary from a command path.
func humanizePath(path []string) string {
	joined := strings.TrimSpace(strings.Join(path, " "))
	if joined == "" {
		return ""
	}
	return strings.ToUpper(joined[:1]) + joined[1:]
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

// dedupeFlags drops repeated flag names, keeping the first occurrence and
// upgrading the Global marker when a later section repeats the flag.
func dedupeFlags(flags []spellbook.Flag) []spellbook.Flag {
	seen := make(map[string]int, len(flags))
	out := make([]spellbook.Flag, 0, len(flags))
	for _, f := range flags {
		if idx, exists := seen[f.Name]; exists {
			if f.Global && !out[idx].Global {
				out[idx].Global = true
			}
			continue
		}
		seen[f.Name] = len(out)
		out = append(out, f)
	}
	return out
}

// usageBoilerplate lists usage tokens that never describe positional
// arguments. Bracketed uppercase tokens such as [COMMAND] are real
// placeholders and are intentionally absent.
var usageBoilerplate = map[string]bool{
	"[options]":    true,
	"[OPTIONS]":    true,
	"[flags]":      true,
	"[options...]": true,
	"[command]":    true,
	"[commands]":   true,
	"options":      true,
	"flags":        true,
}

// isLowerWord reports whether a token is a lowercase command word such as
// "docker" or "compose".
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

// groupDelta returns the net bracket and parenthesis delta of a usage token
// so grouped alternatives can be skipped as one unit.
func groupDelta(token string) int {
	return strings.Count(token, "(") + strings.Count(token, "[") -
		strings.Count(token, ")") - strings.Count(token, "]")
}

// argToken converts one usage token into a positional argument. It reports
// whether the token is a usable argument at all.
func argToken(token string) (name string, optional bool, variadic bool, ok bool) {
	if strings.HasPrefix(token, "-") || token == "|" {
		return "", false, false, false
	}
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
		// A flag specification inside brackets is not an argument.
		return "", false, false, false
	}
	// Real usage placeholders are uppercase words or angle quoted text such
	// as curl's <url>. Lowercase tokens are command words or prose.
	if !strings.HasPrefix(token, "<") && !containsUpper(body) {
		return "", false, false, false
	}
	return body, optional, variadic, true
}

// containsUpper reports whether s contains any uppercase letter.
func containsUpper(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r >= 'A' && r <= 'Z' })
}

// usageArgs extracts positional arguments from usage lines. Lowercase command
// words are skipped, grouped alternatives such as "(TYPE | NAME)" are ignored
// as one unit, and pipe separated alternatives merge into a single argument.
func usageArgs(usage []string) []spellbook.Arg {
	var args []spellbook.Arg
	seen := map[string]bool{}
	for _, line := range usage {
		tokens := strings.Fields(line)
		i := 0
		for i < len(tokens) && isLowerWord(tokens[i]) {
			i++
		}
		depth := 0
		joinNext := false
		for ; i < len(tokens); i++ {
			token := tokens[i]
			if depth > 0 {
				depth += groupDelta(token)
				continue
			}
			if delta := groupDelta(token); delta > 0 {
				depth = delta
				continue
			}
			if strings.HasPrefix(token, "[") && strings.Contains(token, "(") {
				// A flag usage group such as [(-o|--output=)json|yaml].
				continue
			}
			if token == "|" {
				if len(args) > 0 {
					args[len(args)-1].Name += " |"
					joinNext = true
				}
				continue
			}
			if usageBoilerplate[token] {
				continue
			}
			if joinNext {
				if len(args) > 0 && (token == "-" || !strings.HasPrefix(token, "-")) {
					args[len(args)-1].Name += " " + token
				}
				joinNext = false
				continue
			}
			name, optional, variadic, ok := argToken(token)
			if !ok {
				continue
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			args = append(args, spellbook.Arg{Name: name, Required: !optional, Variadic: variadic})
		}
	}
	for i := range args {
		args[i].Name = strings.TrimSuffix(args[i].Name, " |")
		args[i].Name = strings.TrimSpace(args[i].Name)
	}
	out := args[:0]
	for _, arg := range args {
		if arg.Name != "" {
			out = append(out, arg)
		}
	}
	return out
}

// appendIntentWords adds space separated words to an intent string without
// duplicates, preserving the first-seen order.
func appendIntentWords(intent, words string) string {
	existing := map[string]bool{}
	for _, w := range strings.Fields(intent) {
		existing[w] = true
	}
	out := strings.Fields(intent)
	for _, w := range strings.Fields(words) {
		w = strings.ToLower(w)
		if !existing[w] {
			existing[w] = true
			out = append(out, w)
		}
	}
	return strings.Join(out, " ")
}

// synonymWords maps a command path token to extra search keywords. The groups
// mirror the deterministic intent vocabulary shared by all spell adapters.
func synonymWords(token string) []string {
	switch token {
	case "delete", "remove", "rm", "rmi", "destroy", "terminate", "purge", "kill", "drain":
		return []string{"delete", "remove", "destroy", "terminate", "purge"}
	case "list", "ls", "ps", "show", "get", "describe", "view", "inspect", "status", "history", "search", "top":
		return []string{"list", "show", "get", "describe"}
	case "create", "new", "add", "init", "import":
		return []string{"create", "new", "add"}
	case "update", "edit", "modify", "set", "patch", "replace", "rename":
		return []string{"update", "edit", "modify"}
	case "deploy", "publish", "release", "push", "upload":
		return []string{"deploy", "publish", "release"}
	case "logs", "log":
		return []string{"logs"}
	case "exec", "run", "start", "attach":
		return []string{"exec", "run"}
	case "config", "configure", "context":
		return []string{"config"}
	case "secret", "secrets":
		return []string{"secrets"}
	case "network", "dns":
		return []string{"network", "dns"}
	case "apply":
		return []string{"apply"}
	case "scale", "autoscale":
		return []string{"scale"}
	case "prune":
		return []string{"prune"}
	case "image", "images", "container", "containers", "volume", "volumes":
		return []string{"images", "containers"}
	}
	return nil
}

// intentFor builds the intent keyword string from path words, their synonym
// groups, and extra words such as documented aliases.
func intentFor(path []string, extra ...string) string {
	seen := map[string]bool{}
	var words []string
	add := func(word string) {
		word = strings.ToLower(strings.TrimSpace(word))
		if word == "" || seen[word] {
			return
		}
		seen[word] = true
		words = append(words, word)
	}
	var tokens []string
	for _, part := range path {
		tokens = append(tokens, strings.Split(strings.ToLower(part), "-")...)
	}
	for _, token := range tokens {
		add(token)
	}
	for _, token := range tokens {
		for _, synonym := range synonymWords(token) {
			add(synonym)
		}
	}
	for _, item := range extra {
		for _, word := range strings.Fields(item) {
			add(word)
		}
	}
	return strings.Join(words, " ")
}

// destructiveVerbs lists command path tokens that mark an entry as
// destructive for the runner confirmation flow.
var destructiveVerbs = map[string]bool{
	"delete":    true,
	"remove":    true,
	"rm":        true,
	"rmi":       true,
	"prune":     true,
	"drain":     true,
	"destroy":   true,
	"terminate": true,
	"force":     true,
	"clean":     true,
	"wipe":      true,
	"uninstall": true,
	"kill":      true,
	"purge":     true,
	"reset":     true,
	"drop":      true,
}

// riskHints returns the deterministic risk hints for a command path.
func riskHints(path []string) []string {
	for _, part := range path {
		for _, token := range strings.Split(strings.ToLower(part), "-") {
			if destructiveVerbs[token] {
				return []string{"destructive"}
			}
		}
	}
	return nil
}
