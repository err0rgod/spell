package kubectl

import (
	"strings"
	"unicode"

	"spell/internal/helptext"
)

// sanitizeBase is the first private use rune used to shield ASCII symbol
// characters from helptext.Sanitize.
const sanitizeBase = 0xF0000

// sanitizeHelp normalizes captured help text with helptext.Sanitize while
// protecting printable ASCII symbol characters. Sanitize replaces unicode
// symbol category runes with spaces, which includes ASCII characters such as
// "$", "=", and "<" that CLI help relies on; they are swapped to private use
// sentinels for the duration of the call and restored afterwards. The result
// is deterministic and the function is idempotent.
func sanitizeHelp(text string) string {
	// Decorative bullets become ASCII hyphens; helptext.Sanitize leaves
	// them alone because they are punctuation, not symbols.
	text = strings.ReplaceAll(text, "\u2022", "-")
	text = strings.ReplaceAll(text, "\u00b7", "-")
	var protected []rune
	masked := strings.Map(func(r rune) rune {
		if r >= 0x20 && r <= 0x7E && unicode.IsSymbol(r) {
			protected = append(protected, r)
			return rune(sanitizeBase + len(protected))
		}
		return r
	}, text)
	cleaned := helptext.Sanitize(masked)
	return strings.Map(func(r rune) rune {
		idx := int(r) - sanitizeBase - 1
		if idx >= 0 && idx < len(protected) {
			return protected[idx]
		}
		if r >= sanitizeBase {
			// A sentinel that lost its mapping is private use noise.
			return -1
		}
		return r
	}, cleaned)
}
