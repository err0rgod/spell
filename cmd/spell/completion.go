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

# Cycle suggestions in place on Tab and Shift-Tab, like a menu, instead of
# printing the candidate list again for ambiguous prefixes. Only bind when
# readline is available (interactive bash); failures are ignored so sourcing
# the script in non-interactive shells or minimal environments stays safe.
if [ -n "${BASH_VERSION-}" ] && [ -n "${PS1+x}" ]; then
    if bind "set show-all-if-ambiguous on" 2>/dev/null; then
        bind "set completion-ignore-case on" 2>/dev/null || true
        bind "set menu-complete-display-prefix on" 2>/dev/null || true
        bind '"\t": menu-complete' 2>/dev/null || true
        bind '"\e[Z": menu-complete-backward' 2>/dev/null || true
    fi
fi
`

// zshCompletionScript defines _spell and registers it with compdef when
// compdef is available. It rebuilds the line up to the cursor from words,
// CURRENT, and PREFIX, strips the leading "spell" command word, and passes
// each plain candidate to compadd.
const zshCompletionScript = `#compdef spell
# zsh completion for spell
_spell() {
    local line rest out head candidate cprefix creset
    local -a candidates displays
    cprefix=''
    creset=''
    if [[ -z "${NO_COLOR:-}" && "${TERM:-}" != "dumb" ]]; then
        cprefix=$'\e[96m'
        creset=$'\e[39m'
    fi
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
    # Show each candidate as the full command line it would produce, one per
    # line (compadd -l), matching the PSReadLine list view. Color the typed
    # prefix bright cyan like PowerShell predictive IntelliSense, keeping the
    # completion suffix in the terminal default foreground.
    head="${line[1,$(( ${#line} - ${#PREFIX} ))]}"
    while IFS= read -r candidate; do
        [[ -n "$candidate" ]] || continue
        candidates+=("$candidate")
        displays+=("${cprefix}${head}${creset}${candidate}")
    done <<< "$out"
    if (( ${#candidates} )); then
        compadd -Q -l -d displays -- "${candidates[@]}"
    fi
    return 0
}
# Initialize completion if the user has not already run compinit (for
# example a fresh macOS account with only this file in ~/.zshrc).
if (( ! $+functions[compdef] )); then
    autoload -Uz compinit
    compinit -u 2>/dev/null || true
fi
# Enable zsh's navigable completion menu (Tab and arrow keys select candidates)
# and load the complist module it needs.
zmodload -i zsh/complist 2>/dev/null || true
zstyle ':completion:*' menu yes select
# Hide zsh-autocomplete's common-substring helper line so only full command
# lines remain in the live list.
zstyle ':completion:*:unambiguous' format '' 2>/dev/null || true
if (( $+functions[compdef] )); then
    compdef _spell spell
fi
# Quiet mode (spell quiet on): restrict zsh-autocomplete's live suggestions
# to command lines that start with the spell command word.
typeset -g _spell_quiet=0
if (( $+commands[spell] )) && [[ "$(command spell quiet --check 2>/dev/null)" == "on" ]]; then
    _spell_quiet=1
fi
_spell_quiet_command_line() {
    local line="${BUFFER#"${BUFFER%%[![:space:]]*}"}"
    local word="${line%%[[:space:]]*}"
    word="${(Q)word}"
    word="${word##*/}"
    [[ "$word" == "spell" || "$word" == "spell.exe" ]]
}
_spell_quiet_wrap_autocomplete() {
    (( _spell_quiet )) || return 0
    (( $+functions[.autocomplete:async:complete] )) || return 0
    (( ! $+functions[.autocomplete:async:complete:_spell_orig] )) || return 0
    functions[.autocomplete:async:complete:_spell_orig]="$functions[.autocomplete:async:complete]"
    .autocomplete:async:complete() {
        if [[ -z "${BUFFER-}" ]] || ! _spell_quiet_command_line; then
            .autocomplete__async-reset-state 2>/dev/null
            builtin zle -Rc 2>/dev/null
            return 0
        fi
        .autocomplete:async:complete:_spell_orig "$@"
    }
}
_spell_quiet_wrap_autocomplete
if (( _spell_quiet )) && (( $+functions[.autocomplete:async:complete] )); then
    autoload -Uz add-zsh-hook 2>/dev/null || true
    if (( $+functions[add-zsh-hook] )); then
        add-zsh-hook precmd _spell_quiet_wrap_autocomplete
    fi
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
// and emits one CompletionResult per plain candidate. On PowerShell 7.2+ with
// PSReadLine 2.2.2 or newer it also loads the optional SpellPredictor module
// and enables predictive IntelliSense when available. All predictor steps run
// inside a version guard and a silent try/catch so older hosts parse the
// script unchanged and any predictor failure leaves the tab completer intact.
// Keep this script ASCII-only and avoid PowerShell 7-only syntax at parse time.
const powershellCompletionScript = `# PowerShell completion for spell
function Test-SpellCompletionLine {
    param([string]$Line)
    if ([string]::IsNullOrEmpty($Line)) { return $false }
    $text = $Line.TrimStart()
    if ([string]::IsNullOrEmpty($text)) { return $false }
    if ($text.StartsWith('&')) { $text = $text.Substring(1).TrimStart() }
    if ([string]::IsNullOrEmpty($text)) { return $false }
    $word = ''
    if ($text[0] -eq '"' -or $text[0] -eq "'") {
        $quote = $text[0]
        $end = $text.IndexOf($quote, 1)
        if ($end -lt 0) { $end = $text.Length }
        $word = $text.Substring(1, $end - 1)
    } else {
        $end = $text.Length
        for ($i = 0; $i -lt $text.Length; $i++) {
            $ch = $text[$i]
            if ($ch -eq ' ' -or $ch -eq [char]9) { $end = $i; break }
        }
        $word = $text.Substring(0, $end)
    }
    $slash = $word.LastIndexOfAny([char[]]@('\', '/'))
    if ($slash -ge 0) { $word = $word.Substring($slash + 1) }
    return ($word -ieq 'spell' -or $word -ieq 'spell.exe')
}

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

# Predictive IntelliSense for spell (PowerShell 7.2+ with PSReadLine 2.2.2+).
# Older hosts parse and skip this block. Any failure is ignored silently and
# leaves the tab completer above in place.
if ($PSVersionTable.PSVersion -ge [version]'7.2') {
    try {
        if ([string]::IsNullOrEmpty($env:SPELL_NO_PREDICTION)) {
            $spellPredictorLoaded = $false
            try {
                $spellExistingPredictor = Get-Module -Name SpellPredictor -ErrorAction SilentlyContinue | Select-Object -First 1
                if ($null -ne $spellExistingPredictor) {
                    $spellPredictorLoaded = $true
                }
            } catch {
                $spellPredictorLoaded = $false
            }
            if (-not $spellPredictorLoaded) {
                $spellPredictorCandidates = @()
                try {
                    if (-not [string]::IsNullOrEmpty($env:SPELL_PREDICTOR_DIR)) {
                        $spellPredictorCandidates += (Join-Path (Join-Path $env:SPELL_PREDICTOR_DIR 'SpellPredictor') 'SpellPredictor.psd1')
                        $spellPredictorCandidates += (Join-Path $env:SPELL_PREDICTOR_DIR 'SpellPredictor.psd1')
                    }
                } catch {
                }
                try {
                    if (-not [string]::IsNullOrEmpty($PSScriptRoot)) {
                        $spellPredictorCandidates += (Join-Path (Join-Path $PSScriptRoot 'SpellPredictor') 'SpellPredictor.psd1')
                        $spellPredictorCandidates += (Join-Path $PSScriptRoot 'SpellPredictor.psd1')
                    }
                } catch {
                }
                try {
                    $spellCommand = Get-Command -Name spell -ErrorAction SilentlyContinue | Select-Object -First 1
                    if ($null -ne $spellCommand -and -not [string]::IsNullOrEmpty($spellCommand.Source)) {
                        $spellBinDir = Split-Path -Parent $spellCommand.Source
                        if (-not [string]::IsNullOrEmpty($spellBinDir)) {
                            $spellPredictorCandidates += (Join-Path (Join-Path $spellBinDir 'SpellPredictor') 'SpellPredictor.psd1')
                        }
                    }
                } catch {
                }
                try {
                    if (-not [string]::IsNullOrEmpty($HOME)) {
                        $spellPredictorCandidates += (Join-Path (Join-Path (Join-Path (Join-Path (Join-Path $HOME '.local') 'share') 'spell') 'SpellPredictor') 'SpellPredictor.psd1')
                    }
                } catch {
                }
                foreach ($spellPredictorPath in $spellPredictorCandidates) {
                    try {
                        if (Test-Path -LiteralPath $spellPredictorPath -PathType Leaf) {
                            $null = Import-Module -Name $spellPredictorPath -ErrorAction Stop -WarningAction SilentlyContinue
                            $spellPredictorLoaded = $true
                            break
                        }
                    } catch {
                    }
                }
            }
            if ($spellPredictorLoaded) {
                $spellPsReadLine = $null
                try {
                    $spellPsReadLine = Get-Module -Name PSReadLine -ErrorAction SilentlyContinue | Select-Object -First 1
                    if ($null -eq $spellPsReadLine) {
                        $null = Import-Module -Name PSReadLine -ErrorAction SilentlyContinue -WarningAction SilentlyContinue
                        $spellPsReadLine = Get-Module -Name PSReadLine -ErrorAction SilentlyContinue | Select-Object -First 1
                    }
                } catch {
                    $spellPsReadLine = $null
                }
                $spellPredictionReady = $false
                if ($null -ne $spellPsReadLine) {
                    try {
                        if ([version]$spellPsReadLine.Version -ge [version]'2.2.2') {
                            $spellPredictionReady = $true
                        }
                    } catch {
                        $spellPredictionReady = $false
                    }
                }
                if ($spellPredictionReady) {
                    $spellSetOption = Get-Command -Name Set-PSReadLineOption -ErrorAction SilentlyContinue
                    if ($null -ne $spellSetOption -and
                        $spellSetOption.Parameters.ContainsKey('PredictionSource') -and
                        $spellSetOption.Parameters.ContainsKey('PredictionViewStyle')) {
                        $spellView = 'ListView'
                        if ($env:SPELL_PSREADLINE_VIEW -eq 'InlineView') {
                            $spellView = 'InlineView'
                        }
                        $spellQuiet = $false
                        try {
                            $spellQuietOut = @(& spell quiet --check 2>$null)
                            if ($spellQuietOut.Count -gt 0 -and ([string]$spellQuietOut[0]).Trim() -eq 'on') {
                                $spellQuiet = $true
                            }
                        } catch {
                            $spellQuiet = $false
                        }
                        $spellPredictionSource = 'HistoryAndPlugin'
                        if ($spellQuiet) {
                            $spellPredictionSource = 'Plugin'
                        }
                        $spellPredictionEnabled = $false
                        try {
                            Set-PSReadLineOption -PredictionSource $spellPredictionSource -PredictionViewStyle $spellView -ErrorAction Stop
                            $spellPredictionEnabled = $true
                        } catch {
                            if ($spellPredictionSource -ne 'Plugin') {
                                try {
                                    Set-PSReadLineOption -PredictionSource Plugin -PredictionViewStyle $spellView -ErrorAction Stop
                                    $spellPredictionEnabled = $true
                                } catch {
                                    $spellPredictionEnabled = $false
                                }
                            }
                        }
                        if ($spellPredictionEnabled) {
                            try {
                                Set-PSReadLineKeyHandler -Key Tab -ScriptBlock {
                                    param($key, $arg)
                                    $spellLine = ''
                                    $spellCursor = 0
                                    try {
                                        [Microsoft.PowerShell.PSConsoleReadLine]::GetBufferState([ref]$spellLine, [ref]$spellCursor)
                                    } catch {
                                        return
                                    }
                                    if (-not (Test-SpellCompletionLine $spellLine)) {
                                        try {
                                            [Microsoft.PowerShell.PSConsoleReadLine]::TabCompleteNext($key, $arg)
                                        } catch {
                                        }
                                        return
                                    }
                                    $spellBefore = $spellLine
                                    # InlineView accepts with AcceptSuggestion; ListView selects
                                    # the top item with NextSuggestion. Never fall back to
                                    # filesystem completion on a spell line.
                                    try {
                                        [Microsoft.PowerShell.PSConsoleReadLine]::AcceptSuggestion($key, $arg)
                                        [Microsoft.PowerShell.PSConsoleReadLine]::GetBufferState([ref]$spellLine, [ref]$spellCursor)
                                        if ($spellLine -ne $spellBefore) { return }
                                        [Microsoft.PowerShell.PSConsoleReadLine]::NextSuggestion($key, $arg)
                                        [Microsoft.PowerShell.PSConsoleReadLine]::GetBufferState([ref]$spellLine, [ref]$spellCursor)
                                        if ($spellLine -ne $spellBefore) { return }
                                    } catch {
                                    }
                                    $spellTrimmed = $spellLine.TrimStart()
                                    if ($spellTrimmed -notmatch '\s') { return }
                                    if ($spellCursor -lt $spellLine.Length) { return }
                                    $spellStripped = $spellTrimmed -replace '^\S+\s*', ''
                                    $spellLines = @()
                                    try {
                                        $spellLines = @(& spell complete "--line=$spellStripped" "--cursor=$($spellStripped.Length)" --plain 2>$null)
                                    } catch {
                                        return
                                    }
                                    $spellCandidate = $null
                                    foreach ($spellItem in $spellLines) {
                                        if (-not [string]::IsNullOrWhiteSpace([string]$spellItem)) {
                                            $spellCandidate = [string]$spellItem
                                            break
                                        }
                                    }
                                    if ($null -eq $spellCandidate) { return }
                                    $spellTokenStart = $spellLine.Length
                                    while ($spellTokenStart -gt 0) {
                                        $spellChar = $spellLine[$spellTokenStart - 1]
                                        if ($spellChar -eq ' ' -or $spellChar -eq [char]9) { break }
                                        $spellTokenStart--
                                    }
                                    try {
                                        [Microsoft.PowerShell.PSConsoleReadLine]::Replace($spellTokenStart, $spellLine.Length - $spellTokenStart, $spellCandidate)
                                    } catch {
                                    }
                                } -ErrorAction Stop
                            } catch {
                            }
                        }
                    }
                }
            }
        }
    } catch {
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
