package gcloud

import "strings"

// sanitizeText normalizes extracted docs text to deterministic, printable,
// emoji-free text.
//
// It deliberately does not call helptext.Sanitize: that helper folds every
// Unicode math symbol to a space, which rewrites '=' to ' ' and corrupts
// flag text such as "--format=VALUE". This local version keeps math symbols
// and only removes control characters, decorative box drawing, zero-width
// and bidi characters, and emoji pictographs.
func sanitizeText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	// Ellipsis and acute accent appear in gcloud docs HTML entities.
	s = strings.ReplaceAll(s, "\u2026", "...")
	s = strings.ReplaceAll(s, "\u00B4", "'")
	s = strings.Map(func(r rune) rune {
		switch r {
		case '\u2014', '\u2013':
			// Em and en dashes are banned in spellbook data.
			return '-'
		case '\u2018', '\u2019':
			return '\''
		case '\u201c', '\u201d':
			return '"'
		case '\u00a0':
			return ' '
		case '\t':
			return ' '
		}
		// Braille spinner glyphs and box drawing are decoration.
		if r >= 0x2500 && r <= 0x259f {
			return ' '
		}
		// Emoji, pictographs, and dingbats.
		if r >= 0x1F000 && r <= 0x1FAFF {
			return ' '
		}
		if r >= 0x2600 && r <= 0x27BF {
			return ' '
		}
		// Variation selectors and zero-width or bidi control characters.
		if r >= 0xFE00 && r <= 0xFE0F {
			return ' '
		}
		if r >= 0x200B && r <= 0x200F {
			return ' '
		}
		if r >= 0x202A && r <= 0x202E {
			return ' '
		}
		if r < 0x20 && r != '\n' {
			return ' '
		}
		return r
	}, s)
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	var out []string
	blanks := 0
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			blanks++
			if blanks > 1 {
				continue
			}
			out = append(out, "")
			continue
		}
		blanks = 0
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// firstSentence returns the first sentence of s on one line. It mirrors the
// shared helptext.FirstSentence behavior but keeps '=' and truncates on rune
// boundaries.
func firstSentence(s string) string {
	s = strings.Join(strings.Fields(sanitizeText(s)), " ")
	if i := strings.IndexAny(s, ".!?"); i >= 0 {
		candidate := s[:i+1]
		if len([]rune(candidate)) >= 12 {
			return strings.TrimSpace(candidate)
		}
	}
	if len([]rune(s)) > 160 {
		return strings.TrimSpace(string([]rune(s)[:157])) + "..."
	}
	return s
}

// truncateRunes cuts s to at most max runes without splitting a rune.
func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return strings.TrimSpace(string(runes[:max])) + "..."
}
