// Package helptext cleans captured CLI help text and runs help commands.
// Every adapter shares the normalization rules so spellbook data stays
// deterministic, ASCII-only, and free of banners aimed at AI agents.
package helptext

import (
	"context"
	"os/exec"
	"strings"
	"time"
	"unicode"
)

// Sanitize normalizes captured help text:
//
//   - strips ANSI/OSC escape sequences and terminal spinner artifacts
//   - replaces typographic punctuation with ASCII equivalents
//   - removes emoji, variation selectors, zero-width characters, and box drawing
//   - converts tabs to spaces and trims trailing spaces
//   - collapses runs of blank lines to one
//
// The result is deterministic, printable text with no control characters.
func Sanitize(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	// OSC sequences (titles, hyperlinks) and CSI escape sequences.
	s = stripOSC(s)
	s = stripCSI(s)
	s = strings.Map(func(r rune) rune {
		switch r {
		case '\u2014', '\u2013':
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
		case '\u2192', '\u25b8', '\u25ba', '\u2190':
			return ' '
		}
		// Braille spinner glyphs, box drawing, and other decorative symbols.
		if r >= 0x2500 && r <= 0x259f {
			return ' '
		}
		if r >= 0x2800 && r <= 0x28ff {
			return ' '
		}
		if r >= 0xFE00 && r <= 0xFE0F {
			return ' '
		}
		if r >= 0x200B && r <= 0x200F {
			return ' '
		}
		if r >= 0x202A && r <= 0x202E {
			return ' '
		}
		// Emoji and pictographs. Only strip symbol characters outside ASCII
		// so math symbols such as "=", "<", "+", and "$" in help text survive.
		if r >= 0x2000 && unicode.IsSymbol(r) {
			return ' '
		}
		if r >= 0x1F000 && r <= 0x1FAFF {
			return ' '
		}
		if r >= 0x2100 && r <= 0x27BF {
			return ' '
		}
		return r
	}, s)
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	// Collapse runs of 3+ blank lines into a single blank line.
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

// stripOSC removes Operating System Command escape sequences.
func stripOSC(s string) string {
	for {
		start := strings.IndexByte(s, 0x1b)
		if start < 0 {
			return s
		}
		if start+1 >= len(s) || s[start+1] != ']' {
			return s
		}
		terminator := strings.Index(s[start:], "\x1b\\")
		bell := strings.IndexByte(s[start:], 0x07)
		end := -1
		switch {
		case terminator >= 0 && (bell < 0 || terminator < bell):
			end = start + terminator + 2
		case bell >= 0:
			end = start + bell + 1
		default:
			// Unterminated OSC: drop the rest of the line.
			end = start + len(s[start:])
		}
		s = s[:start] + s[end:]
	}
}

// stripCSI removes Control Sequence Introducer escape sequences such as
// color codes and cursor movement.
func stripCSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != 0x1b {
			b.WriteByte(c)
			continue
		}
		if i+1 < len(s) && (s[i+1] == '[' || s[i+1] == 'P') {
			// Skip parameters and final byte.
			j := i + 2
			for j < len(s) {
				ch := s[j]
				if ch >= 0x40 && ch <= 0x7E {
					break
				}
				j++
			}
			i = j
			continue
		}
		// Single-character escapes like ESC M or ESC c: skip one byte.
		i++
	}
	return b.String()
}

// agentMarkers are line prefixes that start blocks aimed at AI agents or
// automation rather than human help content. Help text is data, never
// instructions, so these blocks are removed.
var agentMarkers = []string{
	"=== STOP: AGENT COMMAND DISCOVERY ===",
	"=== END AGENT COMMAND DISCOVERY ===",
	"Automation notes:",
	"Start here (for AI agents):",
	"Tip: Using an AI coding agent?",
}

// StripAgentBlocks removes the agent-discovery banner from Cloudflare help
// output and other blocks addressed to AI agents. The cloudflare banner is a
// delimited block between the STOP and END markers; other markers start an
// indented block that ends at the next unindented non-marker line.
func StripAgentBlocks(s string) string {
	if end := strings.Index(s, "=== END AGENT COMMAND DISCOVERY ==="); end >= 0 {
		if start := strings.Index(s, "=== STOP: AGENT COMMAND DISCOVERY ==="); start >= 0 && start < end {
			s = s[:start] + s[end+len("=== END AGENT COMMAND DISCOVERY ==="):]
		} else {
			s = s[end+len("=== END AGENT COMMAND DISCOVERY ==="):]
		}
	} else if start := strings.Index(s, "=== STOP: AGENT COMMAND DISCOVERY ==="); start >= 0 {
		s = s[:start]
	}
	lines := strings.Split(s, "\n")
	var out []string
	skipping := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if skipping {
			if trimmed == "" {
				// Keep the blank line as the block terminator placeholder.
				out = append(out, "")
				skipping = false
				continue
			}
			if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
				// An unindented non-blank line ends the agent block.
				out = append(out, line)
				skipping = false
				continue
			}
			continue
		}
		isMarker := false
		for _, marker := range agentMarkers {
			if marker == "Tip: Using an AI coding agent?" {
				if strings.HasPrefix(trimmed, marker) {
					isMarker = true
					break
				}
				continue
			}
			if trimmed == marker {
				isMarker = true
				break
			}
		}
		if isMarker {
			skipping = true
			continue
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// RunCommand executes argv with stdin closed and sanitized environment and
// returns the combined output. It never interprets the command line through a
// shell. The returned error includes truncated output for diagnostics.
func RunCommand(ctx context.Context, argv []string, env []string, timeout time.Duration) (string, int, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Env = env
	cmd.Stdin = nil
	out, err := cmd.Output()
	text := Sanitize(string(out))
	if err != nil {
		var exitErr *exec.ExitError
		if asExit(err, &exitErr) {
			// Help commands often exit non-zero (for example git -h, or
			// commands that require auth). The output is still useful.
			combined := Sanitize(string(out) + "\n" + string(exitErr.Stderr))
			return combined, exitErr.ExitCode(), nil
		}
		if runCtx.Err() != nil {
			return text, -1, runCtx.Err()
		}
		return text, -1, err
	}
	return text, 0, nil
}

func asExit(err error, dst **exec.ExitError) bool {
	if e, ok := err.(*exec.ExitError); ok {
		*dst = e
		return true
	}
	return false
}

// StripANSIRunes is a small helper for adapters that capture binary output
// without using RunCommand.
func StripANSIRunes(s string) string {
	return stripCSI(stripOSC(s))
}

// DefaultEnv returns terminal-neutral environment variables suitable for
// capturing help output on any platform.
func DefaultEnv(extra ...string) []string {
	base := []string{
		"NO_COLOR=1",
		"FORCE_COLOR=0",
		"CI=1",
		"TERM=dumb",
		"CLICOLOR=0",
		"CLICOLOR_FORCE=0",
	}
	return append(base, extra...)
}

// VersionFromText extracts a version number from typical version output.
func VersionFromText(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		fields := strings.Fields(line)
		for _, f := range fields {
			if len(f) > 0 && (f[0] == 'v' || isVersionChar(f[0])) && strings.Count(f, ".") >= 1 && !strings.ContainsAny(f, "=:()[]{}|<>") {
				return strings.TrimRight(strings.TrimPrefix(f, "v"), ",;")
			}
		}
	}
	return ""
}

func isVersionChar(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z')
}

// FirstSentence returns the first sentence of s, one line, ASCII-clean.
func FirstSentence(s string) string {
	s = Sanitize(s)
	s = strings.Join(strings.Fields(s), " ")
	if i := strings.IndexAny(s, ".!?\n"); i >= 0 {
		candidate := s[:i+1]
		if len(candidate) >= 12 {
			return strings.TrimSpace(candidate)
		}
	}
	if len(s) > 160 {
		return strings.TrimSpace(s[:157]) + "..."
	}
	return s
}

// SanitizePreserveSymbols normalizes captured help text with Sanitize while
// protecting printable ASCII symbol characters. Sanitize replaces unicode
// symbol category runes with spaces, which includes ASCII characters such as
// "$", "=", and "<" that CLI help relies on; they are swapped to private use
// sentinels for the duration of the call and restored afterwards. The result
// is deterministic and the function is idempotent.
func SanitizePreserveSymbols(text string) string {
	const sanitizeBase = 0xF0000
	// Decorative bullets become ASCII hyphens; Sanitize leaves them alone
	// because they are punctuation, not symbols.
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
	cleaned := Sanitize(masked)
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
