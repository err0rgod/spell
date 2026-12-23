package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
)

// completionUsage is the help text for "spell completion". Keep it ASCII-only.
const completionUsage = `Print a shell completion script for spell.

Usage:
  spell completion <shell>

Shells:
  bash        add to ~/.bashrc: eval "$(spell completion bash)"
  zsh         add to ~/.zshrc after compinit: eval "$(spell completion zsh)"
  fish        install: spell completion fish > ~/.config/fish/completions/spell.fish
  powershell  add to $PROFILE: spell completion powershell | Out-String | Invoke-Expression

pwsh is accepted as an alias for powershell. The scripts complete tool names,
commands, and flags offline by calling
"spell complete --line L --cursor N --plain".
`

// bashCompletionScript defines _spell_complete and registers it for spell.
// It reconstructs the command line up to the cursor from COMP_LINE and
// COMP_POINT, strips the leading "spell" command word, and reads one plain
// candidate per line into COMPREPLY.
const bashCompletionScript = `# bash completion for spell
_spell_complete() {
    local line point remaining len candidates candidate
    if [ -z "${COMP_LINE-}" ]; then
        return 0
    fi
    point="${COMP_POINT:-${#COMP_LINE}}"
    line="${COMP_LINE:0:point}"
    # Trim leading whitespace.
    line="${line#"${line%%[![:space:]]*}"}"
    # Cursor is inside the command word itself: nothing to complete.
    case "$line" in
        *[[:space:]]*) ;;
        *) COMPREPLY=(); return 0 ;;
    esac
    # Drop the leading "spell" (or path to it) and following whitespace.
    remaining="${line#*[[:space:]]}"
    remaining="${remaining#"${remaining%%[![:space:]]*}"}"
    len=${#remaining}
    COMPREPLY=()
    if ! command -v spell >/dev/null 2>&1; then
        return 0
    fi
    candidates="$(command spell complete --line "$remaining" --cursor "$len" --plain 2>/dev/null)" || true
    if [ -z "$candidates" ]; then
        return 0
    fi
    while IFS= read -r candidate; do
        if [ -n "$candidate" ]; then
            COMPREPLY+=("$candidate")
        fi
    done <<< "$candidates"
    return 0
}
complete -F _spell_complete spell
`

// zshCompletionScript defines _spell and registers it with compdef when
// compdef is available. It rebuilds the line up to the cursor from words,
// CURRENT, and PREFIX, strips the leading "spell" command word, and passes
// each plain candidate to compadd.
const zshCompletionScript = `#compdef spell
# zsh completion for spell
_spell() {
    local line rest out
    local -a candidates
    if (( CURRENT > 1 )); then
        line="${(j: :)words[1,CURRENT-1]} $PREFIX"
    else
        line="$PREFIX"
    fi
    # Cursor is inside the command word itself: nothing to complete.
    case "$line" in
        *[[:space:]]*) ;;
        *) return 0 ;;
    esac
    rest="${line#*[[:space:]]}"
    while [[ "$rest" == [[:space:]]* ]]; do
        rest="${rest#?}"
    done
    if (( ! $+commands[spell] )); then
        return 0
    fi
    out="$(command spell complete --line "$rest" --cursor "${#rest}" --plain 2>/dev/null)"
    if [[ -z "$out" ]]; then
        return 0
    fi
    candidates=(${(f)out})
    if (( ${#candidates} )); then
        compadd -Q -- "${candidates[@]}"
    fi
    return 0
}
if (( $+functions[compdef] )); then
    compdef _spell spell
fi
`

// fishCompletionScript defines __spell_complete and registers it for spell.
// It reads the command line up to the cursor with commandline -cp, strips the
// leading "spell" command word, and prints the plain candidates.
const fishCompletionScript = `# fish completion for spell
function __spell_complete
    set -l line (commandline -cp)
    set line (string trim -l -- "$line")
    string match -qr '\s' -- "$line"; or return
    set -l stripped (string replace -r '^\S+\s*' '' -- "$line")
    set -l len 0
    if test -n "$stripped"
        set len (string length -- "$stripped")
    end
    command -q spell; or return
    command spell complete --line "$stripped" --cursor "$len" --plain 2>/dev/null
end
complete -c spell -f -a '(__spell_complete)'
`

// powershellCompletionScript registers a native argument completer for spell
// that works in Windows PowerShell 5.1 and PowerShell 7. It truncates the
// command AST text at the cursor, strips the leading "spell" command word,
// and emits one CompletionResult per plain candidate.
const powershellCompletionScript = `# PowerShell completion for spell
Register-ArgumentCompleter -Native -CommandName spell -ScriptBlock {
    param($wordToComplete, $commandAst, $cursorPosition)
    try {
        $text = $commandAst.Extent.Text
        if ([string]::IsNullOrEmpty($text)) { return }
        if ($cursorPosition -lt 0) { return }
        if ($cursorPosition -gt $text.Length) {
            # The cursor is past the command text, for example after a
            # trailing space: keep a trailing space so completion sees a new
            # argument position and can suggest tools or commands.
            $line = $text.TrimStart() + ' '
        } else {
            $line = $text.Substring(0, $cursorPosition).TrimStart()
        }
        if ($line -notmatch '\s') { return }
        $stripped = $line -replace '^\S+\s*', ''
        $cursor = $stripped.Length
        $lines = @()
        try {
            # Equals-form flags keep an empty --line (for "spell <TAB>") from
            # being dropped by Windows PowerShell 5.1 native argument passing.
            $lines = @(& spell complete "--line=$stripped" "--cursor=$cursor" --plain 2>$null)
        } catch {
            return
        }
        foreach ($candidate in $lines) {
            if ([string]::IsNullOrWhiteSpace($candidate)) { continue }
            [System.Management.Automation.CompletionResult]::new($candidate, $candidate, 'ParameterValue', $candidate)
        }
    } catch {
        return
    }
}
`

// completionScripts maps shell names and aliases to their completion scripts.
var completionScripts = map[string]string{
	"bash":       bashCompletionScript,
	"zsh":        zshCompletionScript,
	"fish":       fishCompletionScript,
	"powershell": powershellCompletionScript,
	"pwsh":       powershellCompletionScript,
}

// completionSubcommand returns the first positional token when it names the
// completion subcommand. Flags that take a separate value are skipped along
// with their value, matching packSubcommand.
func completionSubcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			return ""
		}
		if strings.HasPrefix(tok, "-") && tok != "-" {
			name := strings.TrimLeft(tok, "-")
			if strings.Contains(name, "=") {
				continue
			}
			if arity, ok := flagArity[name]; ok && !arity && i+1 < len(args) {
				i++
			}
			continue
		}
		if tok == "completion" {
			return tok
		}
		return ""
	}
	return ""
}

// maybeRunCompletionCommand handles "spell completion <shell>" before the
// spellbook is opened so printing a completion script works even when packs
// are unavailable. It writes the script or usage text to w. Missing shells,
// unknown shells, and invalid flags return an exitCoder with status 2.
func maybeRunCompletionCommand(args []string, w io.Writer) (bool, error) {
	if completionSubcommand(args) == "" {
		return false, nil
	}
	cfg, err := parseArgsStage(args, nil, true)
	if err != nil {
		return true, &exitCoder{err: err, code: 2}
	}
	if cfg.helpRequested {
		fmt.Fprint(w, completionUsage)
		return true, nil
	}
	if len(cfg.rest) < 2 {
		return true, &exitCoder{err: errors.New("completion requires a shell: bash, zsh, fish, or powershell"), code: 2}
	}
	if len(cfg.rest) > 2 {
		extra := strings.Join(cfg.rest[2:], " ")
		return true, &exitCoder{err: fmt.Errorf("completion takes one shell, got extra arguments %q", extra), code: 2}
	}
	script, ok := completionScripts[strings.ToLower(cfg.rest[1])]
	if !ok {
		return true, &exitCoder{err: fmt.Errorf("unknown shell %q: expected bash, zsh, fish, or powershell", cfg.rest[1]), code: 2}
	}
	fmt.Fprint(w, script)
	return true, nil
}
