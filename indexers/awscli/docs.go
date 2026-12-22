package awscli

import (
	"html"
	"strings"

	"spell/internal/helptext"
	"spell/internal/textutil"
)

// cleanDoc converts a botocore HTML documentation string into deterministic,
// single-line ASCII text bounded to limit characters. Botocore documentation
// is XHTML with elements such as p, code, a, note, important, i, and b, and
// it contains typographic punctuation and the occasional non-Latin character.
// Tags are removed first, then entities are unescaped, terminal-unfriendly
// runes are normalized by helptext.Sanitize, any remaining non-ASCII runes are
// dropped, and whitespace is collapsed. Truncation keeps whole words where
// possible via textutil.Truncate.
func cleanDoc(s string, limit int) string {
	if s == "" {
		return ""
	}
	s = stripHTMLTags(s)
	s = html.UnescapeString(s)
	s = helptext.Sanitize(s)
	s = dropNonASCII(s)
	s = textutil.NormalizeSpace(s)
	return textutil.Truncate(s, limit)
}

// stripHTMLTags removes every <...> element from s. Botocore never embeds a
// literal "<" as text (it uses &lt;), so a simple scanner is sufficient and
// avoids pulling in a full HTML parser.
func stripHTMLTags(s string) string {
	if !strings.ContainsRune(s, '<') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for {
		start := strings.IndexByte(s, '<')
		if start < 0 {
			b.WriteString(s)
			break
		}
		b.WriteString(s[:start])
		end := strings.IndexByte(s[start:], '>')
		if end < 0 {
			// Unterminated tag: drop the remainder, which is markup noise.
			break
		}
		s = s[start+end+1:]
	}
	return b.String()
}

// dropNonASCII removes every rune outside printable ASCII after helptext
// normalization, so spellbook data never carries leftover decorative glyphs.
func dropNonASCII(s string) string {
	if isASCII(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r >= 0x20 && r <= 0x7E {
			b.WriteRune(r)
		} else if r == ' ' || (r >= '\t' && r <= '\r') {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// isASCII reports whether s contains only ASCII bytes.
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] > 0x7E || s[i] < 0x20 {
			return false
		}
	}
	return true
}
