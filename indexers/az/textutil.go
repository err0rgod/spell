package az

import (
	"context"
	"os/exec"
	"strings"
	"time"
	"unicode"

	"spell/internal/helptext"
)

// sanitizeText normalizes captured CLI text to deterministic, printable,
// emoji-free text.
//
// It deliberately does not call helptext.Sanitize: that helper folds every
// Unicode math symbol to a space, which rewrites '=' to ' ' and corrupts
// flag assignment text such as "--output=json" or SAS URLs in examples. This
// local version keeps math symbols and only removes control characters,
// decorative box drawing, spinners, zero-width and bidi characters, and
// emoji pictographs.
func sanitizeText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.Map(func(r rune) rune {
		switch r {
		case '\u2014', '\u2013':
			// Em and en dashes are banned in spellbook data.
			return '-'
		case '\u2018', '\u2019':
			return '\''
		case '\u201c', '\u201d':
			return '"'
		case '\u2026':
			return ' '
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
		if unicode.IsControl(r) && r != '\n' {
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

// firstSentence mirrors the shared helptext.FirstSentence behavior but uses
// the local sanitizer so text such as flag assignments survives, and it
// truncates on rune boundaries.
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

// runCaptureTimeout bounds one capture process.
const runCaptureTimeout = 20 * time.Second

// runCommand executes argv with a timeout and terminal-neutral environment
// and returns sanitized combined output. It mirrors helptext.RunCommand but
// sanitizes with the local sanitizer so '=' and other math symbols survive.
// Help commands that exit non-zero still yield their output.
func runCommand(ctx context.Context, argv []string, env []string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, runCaptureTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Env = env
	cmd.Stdin = nil
	out, err := cmd.Output()
	text := sanitizeText(helptext.StripANSIRunes(string(out)))
	if err != nil {
		var exitErr *exec.ExitError
		if asExit(err, &exitErr) {
			combined := sanitizeText(helptext.StripANSIRunes(string(out) + "\n" + string(exitErr.Stderr)))
			return combined, nil
		}
		if runCtx.Err() != nil {
			return "", runCtx.Err()
		}
		return text, err
	}
	return text, nil
}

// asExit reports whether err is an exec.ExitError.
func asExit(err error, dst **exec.ExitError) bool {
	if e, ok := err.(*exec.ExitError); ok {
		*dst = e
		return true
	}
	return false
}
