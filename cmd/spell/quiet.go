package main

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"spell/internal/config"
)

// quietUsage is the help text for "spell quiet". Keep it ASCII-only.
const quietUsage = `Control quiet suggestions for shell integration.

Usage:
  spell quiet [status]   show whether quiet mode is on or off
  spell quiet on         only show live suggestions for lines starting with spell
  spell quiet off        restore suggestions for all command lines
  spell quiet --check    print on or off for shell completion scripts

SPELL_QUIET overrides the saved setting for the current process.`

// quietSubcommand returns "quiet" when args invoke the quiet subcommand
// before any other positional token.
func quietSubcommand(args []string) string {
	for _, tok := range args {
		if tok == "--" {
			return ""
		}
		if strings.HasPrefix(tok, "-") && tok != "-" {
			continue
		}
		if tok == "quiet" {
			return tok
		}
		return ""
	}
	return ""
}

// maybeRunQuietCommand handles "spell quiet" before the spellbook is opened.
func maybeRunQuietCommand(args []string, w io.Writer) (bool, error) {
	if quietSubcommand(args) == "" {
		return false, nil
	}
	var rest []string
	for i, tok := range args {
		if tok == "quiet" {
			rest = args[i+1:]
			break
		}
	}
	check := false
	action := ""
	for _, tok := range rest {
		switch tok {
		case "--check":
			check = true
		case "-h", "--help":
			fmt.Fprint(w, quietUsage)
			return true, nil
		case "status":
			if action != "" {
				return true, &exitCoder{err: errors.New("quiet takes one action: status, on, or off"), code: 2}
			}
			action = "status"
		case "on", "true":
			if action != "" {
				return true, &exitCoder{err: errors.New("quiet takes one action: status, on, or off"), code: 2}
			}
			action = "on"
		case "off", "false":
			if action != "" {
				return true, &exitCoder{err: errors.New("quiet takes one action: status, on, or off"), code: 2}
			}
			action = "off"
		default:
			return true, &exitCoder{err: fmt.Errorf("invalid quiet argument %q; expected status, on, or off", tok), code: 2}
		}
	}
	if check && (action == "on" || action == "off") {
		return true, &exitCoder{err: errors.New("--check cannot be combined with on or off"), code: 2}
	}
	if action == "on" || action == "off" {
		if err := config.SetQuiet(action == "on"); err != nil {
			return true, err
		}
	}
	enabled, err := config.QuietEnabled()
	if err != nil {
		if check {
			fmt.Fprintln(w, "off")
			return true, nil
		}
		return true, err
	}
	if check {
		if enabled {
			fmt.Fprintln(w, "on")
		} else {
			fmt.Fprintln(w, "off")
		}
		return true, nil
	}
	if enabled {
		fmt.Fprintln(w, "quiet mode is on")
	} else {
		fmt.Fprintln(w, "quiet mode is off")
	}
	return true, nil
}
