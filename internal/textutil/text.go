// Package textutil contains small text helpers shared by the spellbook
// generator and the search engine.
package textutil

import (
	"strings"
	"unicode"
)

// Tokenize lowercases text and splits it into alphanumeric tokens. It is used
// for vocabulary statistics and query analysis so both agree on token shape.
func Tokenize(text string) []string {
	var tokens []string
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			tokens = append(tokens, b.String())
			b.Reset()
		}
	}
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

// NormalizeSpace collapses all runs of whitespace into single spaces and trims
// the result.
func NormalizeSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// Truncate shortens s to at most max bytes on a rune boundary and appends an
// ellipsis when truncated. It returns the original string when it fits.
func Truncate(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	if max <= 3 {
		return s[:max]
	}
	cut := max - 3
	for cut > 0 && !unicode.IsSpace(rune(s[cut-1])) && !unicode.IsLetter(rune(s[cut])) {
		cut--
	}
	if cut <= 0 {
		cut = max - 3
	}
	return strings.TrimRight(s[:cut], " ,.;:") + "..."
}

// FirstSentence returns the first sentence of s, normalized to a single line.
// It is used to derive short summaries from longer documentation text.
func FirstSentence(s string) string {
	s = NormalizeSpace(s)
	if s == "" {
		return ""
	}
	for i, r := range s {
		if r == '.' || r == '!' || r == '?' {
			rest := s[i+1:]
			if rest == "" || rest[0] == ' ' {
				return strings.TrimSpace(s[:i+1])
			}
		}
	}
	return s
}
