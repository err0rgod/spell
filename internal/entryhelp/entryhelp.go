// Package entryhelp contains the shared helpers that turn parsed CLI help
// documents into spellbook entries.
package entryhelp

import (
	"strings"

	"spell/internal/spellbook"
)

// PickSummary prefers a parent listing summary when the derived summary is
// empty or degenerates into a command invocation rather than prose.
func PickSummary(derived, listed, toolName string) string {
	derived = strings.TrimSpace(derived)
	if listed != "" && (derived == "" || strings.HasPrefix(strings.ToLower(derived), toolName)) {
		return listed
	}
	return derived
}

// FirstParagraph returns the lines of the first non-empty paragraph.
func FirstParagraph(lines []string) []string {
	var out []string
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			break
		}
		out = append(out, line)
	}
	return out
}

// HumanizePath builds a readable fallback summary from a command path.
func HumanizePath(path []string) string {
	joined := strings.TrimSpace(strings.Join(path, " "))
	if joined == "" {
		return ""
	}
	return strings.ToUpper(joined[:1]) + joined[1:]
}

// CollapseSpaces trims and collapses all whitespace runs to single spaces.
func CollapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// TruncateText shortens s to at most max runes and marks the cut.
func TruncateText(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return strings.TrimSpace(string(runes[:max])) + "..."
}

// DedupeFlags drops repeated flag names, keeping the first occurrence and
// upgrading the Global marker when a later section repeats the flag.
func DedupeFlags(flags []spellbook.Flag) []spellbook.Flag {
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

var usageBoilerplate = map[string]bool{
	"[options]":    true,
	"[OPTIONS]":    true,
	"[flags]":      true,
	"[options...]": true,
	"[command]":    true,
	"[commands]":   true,
}

// IsLowerWord reports whether a token is a lowercase command word.
func IsLowerWord(token string) bool {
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

// ArgToken converts one usage token into a positional argument. It reports
// whether the token is a usable argument at all.
func ArgToken(token string) (name string, optional bool, variadic bool, ok bool) {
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
		return "", false, false, false
	}
	if !strings.HasPrefix(token, "<") && !ContainsUpper(body) {
		return "", false, false, false
	}
	return body, optional, variadic, true
}

// ContainsUpper reports whether s contains any uppercase letter.
func ContainsUpper(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r >= 'A' && r <= 'Z' })
}

// UsageArgs extracts positional arguments from usage lines. Lowercase command
// words are skipped, grouped alternatives are ignored as one unit, and pipe
// separated alternatives merge into a single argument. extraBoilerplate adds
// tool-specific ignored tokens.
func UsageArgs(usage []string, extraBoilerplate map[string]bool) []spellbook.Arg {
	var args []spellbook.Arg
	seen := map[string]bool{}
	for _, line := range usage {
		tokens := strings.Fields(line)
		i := 0
		for i < len(tokens) && IsLowerWord(tokens[i]) {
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
				continue
			}
			if token == "|" {
				if len(args) > 0 {
					args[len(args)-1].Name += " |"
					joinNext = true
				}
				continue
			}
			if usageBoilerplate[token] || extraBoilerplate[token] {
				continue
			}
			if joinNext {
				if len(args) > 0 && (token == "-" || !strings.HasPrefix(token, "-")) {
					args[len(args)-1].Name += " " + token
				}
				joinNext = false
				continue
			}
			name, optional, variadic, ok := ArgToken(token)
			if !ok || seen[name] {
				continue
			}
			seen[name] = true
			args = append(args, spellbook.Arg{Name: name, Required: !optional, Variadic: variadic})
		}
	}
	for i := range args {
		args[i].Name = strings.TrimSpace(strings.TrimSuffix(args[i].Name, " |"))
	}
	out := args[:0]
	for _, arg := range args {
		if arg.Name != "" {
			out = append(out, arg)
		}
	}
	return out
}

// AppendIntentWords adds space separated words to an intent string without
// duplicates, preserving the first-seen order.
func AppendIntentWords(intent, words string) string {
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

// SynonymWords maps a command path token to extra search keywords.
func SynonymWords(token string) []string {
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

// IntentFor builds the intent keyword string from path words, their synonym
// groups, and extra words such as documented aliases.
func IntentFor(path []string, extra ...string) string {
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
		for _, synonym := range SynonymWords(token) {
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

// DestructiveVerbs lists command path tokens that mark an entry destructive.
var DestructiveVerbs = map[string]bool{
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

// RiskHints returns the deterministic risk hints for a command path.
func RiskHints(path []string) []string {
	for _, part := range path {
		for _, token := range strings.Split(strings.ToLower(part), "-") {
			if DestructiveVerbs[token] {
				return []string{"destructive"}
			}
		}
	}
	return nil
}
