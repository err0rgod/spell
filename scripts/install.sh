#!/usr/bin/env sh
# Install the spell CLI on Linux or macOS.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/spell-cli/spell/master/scripts/install.sh | sh
#   curl -fsSL https://raw.githubusercontent.com/spell-cli/spell/master/scripts/install.sh | sh -s -- --upgrade
#   curl -fsSL https://raw.githubusercontent.com/spell-cli/spell/master/scripts/install.sh | sh -s -- --downgrade --version v1.8.0
#   ./install.sh [--upgrade | --downgrade] [--version v1.0.0] [--dir /usr/local/bin]
#
# Options:
#   --upgrade              upgrade an existing install to the latest release
#                          (or to --version when it is newer)
#   --downgrade            downgrade an existing install to an older release;
#                          requires --version vX.Y.Z (or SPELL_VERSION)
#   --version vX.Y.Z       install a specific release tag
#   --dir DIR              install directory
#
# Environment:
#   SPELL_VERSION          release tag to install (default: latest)
#   SPELL_INSTALL_DIR      install directory (default: /usr/local/bin if
#                          writable, otherwise $HOME/.local/bin)
#   SPELL_NO_MODIFY_PATH   set to a non-empty value to skip PATH and shell
#                          rc updates (including the PowerShell profile)
#   SPELL_NO_COMPLETION    set to a non-empty value to skip all shell
#                          completion, including PowerShell completion.ps1,
#                          the SpellPredictor module, and the pwsh profile
#   SPELL_NO_PREDICTOR     set to a non-empty value to skip the SpellPredictor
#                          module only (PowerShell 7 tab completion and the
#                          pwsh profile are still installed)
#   SPELL_NO_ZSH_AUTOCOMPLETE
#                          set to a non-empty value to skip installing the
#                          optional zsh-autocomplete plugin (live type-ahead
#                          suggestions in zsh)
#
# The installer adds the install directory to PATH in ~/.profile and in the
# rc files of detected shells, and installs completion for bash, zsh, and
# fish. For zsh it also installs the optional zsh-autocomplete plugin when
# git is available, giving live type-ahead suggestions like PowerShell
# predictive IntelliSense. When PowerShell 7.2 or newer (pwsh) is on PATH, it
# also installs PowerShell completion and the SpellPredictor predictive
# IntelliSense module under ~/.local/share/spell and adds PATH plus
# completion to the pwsh current user profile.
set -eu

REPO="spell-cli/spell"
VERSION="${SPELL_VERSION:-}"
INSTALL_DIR="${SPELL_INSTALL_DIR:-}"
NO_MODIFY_PATH="${SPELL_NO_MODIFY_PATH:-}"
NO_COMPLETION="${SPELL_NO_COMPLETION:-}"
NO_PREDICTOR="${SPELL_NO_PREDICTOR:-}"
NO_ZSH_AUTOCOMPLETE="${SPELL_NO_ZSH_AUTOCOMPLETE:-}"
UPGRADE=0
DOWNGRADE=0

while [ $# -gt 0 ]; do
  case "$1" in
    --upgrade)
      UPGRADE=1
      shift
      ;;
    --downgrade)
      DOWNGRADE=1
      shift
      ;;
    --version)
      VERSION="${2:-}"
      shift 2
      ;;
    --dir)
      INSTALL_DIR="${2:-}"
      shift 2
      ;;
    -h|--help)
      sed -n '2,42p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

if [ "$UPGRADE" = "1" ] && [ "$DOWNGRADE" = "1" ]; then
  echo "spell: use either --upgrade or --downgrade, not both" >&2
  exit 2
fi

warn() {
  echo "spell: warning: $*" >&2
}

# version_cmp prints -1, 0, or 1 comparing two release tags such as v1.8.1.
# Numeric major.minor.patch components are compared in order; a prerelease
# suffix sorts before the corresponding final release.
version_cmp() {
  awk -v a="$1" -v b="$2" 'BEGIN {
    sub(/^[vV]/, "", a)
    sub(/^[vV]/, "", b)
    ai = index(a, "-")
    if (ai > 0) { ap = substr(a, ai + 1); a = substr(a, 1, ai - 1) } else { ap = "" }
    bi = index(b, "-")
    if (bi > 0) { bp = substr(b, bi + 1); b = substr(b, 1, bi - 1) } else { bp = "" }
    na = split(a, av, ".")
    nb = split(b, bv, ".")
    n = na > nb ? na : nb
    for (i = 1; i <= n; i++) {
      x = (i <= na && av[i] ~ /^[0-9]+$/) ? av[i] + 0 : 0
      y = (i <= nb && bv[i] ~ /^[0-9]+$/) ? bv[i] + 0 : 0
      if (x > y) { print 1; exit }
      if (x < y) { print -1; exit }
    }
    if (ap == bp) { print 0; exit }
    if (ap == "") { print 1; exit }
    if (bp == "") { print -1; exit }
    print (ap > bp) ? 1 : -1
  }'
}

# installed_version prints the version tag of the spell binary in INSTALL_DIR,
# or nothing when no installed binary exists there.
installed_version() {
  if [ ! -x "$INSTALL_DIR/spell" ]; then
    return 0
  fi
  "$INSTALL_DIR/spell" --version 2>/dev/null | awk 'NR == 1 { print $NF }'
}

# Escape a value so it can be embedded between double quotes in a POSIX
# shell rc file.
dq_escape() {
  printf '%s' "$1" | sed 's/[\\"$`]/\\&/g'
}

# Escape a value so it can be embedded between double quotes in fish.
fish_escape() {
  printf '%s' "$1" | sed 's/[\\"$]/\\&/g'
}

# Escape a value so it can be embedded between single quotes in PowerShell.
# Inside single quotes PowerShell treats every character literally and escapes
# a single quote by doubling it.
ps_sq_escape() {
  printf '%s' "$1" | sed "s/'/''/g"
}

# build_path_block prints the shared PATH lines, opening the marker block.
# The caller must close the block with "# <<< spell <<<".
build_path_block() {
  dir="$(dq_escape "$INSTALL_DIR")"
  printf '%s\n' \
    '# >>> spell >>>' \
    'case ":$PATH:" in' \
    "  *\":$dir:\"*) ;;" \
    "  *) export PATH=\"$dir:\$PATH\" ;;" \
    'esac'
}

# build_sh_block prints a complete marker block for bash and zsh. The
# optional second argument is the literal completion path to source.
build_sh_block() {
  completion_path="${1:-}"
  build_path_block
  if [ -n "$completion_path" ]; then
    printf '%s\n' "[ -f \"$completion_path\" ] && . \"$completion_path\""
  fi
  printf '%s\n' '# <<< spell <<<'
}

# build_fish_block prints a complete marker block for fish config.
build_fish_block() {
  dir="$(fish_escape "$INSTALL_DIR")"
  printf '%s\n' \
    '# >>> spell >>>' \
    'if type -q fish_add_path' \
    "    fish_add_path -g \"$dir\"" \
    'else' \
    "    if not contains -- \"$dir\" \$PATH" \
    "        set -gx PATH \"$dir\" \$PATH" \
    '    end' \
    'end' \
    '# <<< spell <<<'
}

# upsert_block replaces an existing marker block in FILE with the contents of
# BLOCK_FILE, appends the block when none exists, and drops duplicate blocks.
# The file is only rewritten when its contents change. Writes happen in place
# so permissions and symlinked dotfiles are preserved.
upsert_block() {
  file="$1"
  block_file="$2"
  dir="$(dirname "$file")"
  tmp="$(mktemp "$dir/.spell.XXXXXX")" || {
    warn "could not create a temporary file in $dir"
    return 1
  }
  if BLOCK_FILE="$block_file" awk '
    BEGIN {
      block = ""
      while ((getline line < ENVIRON["BLOCK_FILE"]) > 0) {
        block = block line "\n"
      }
      close(ENVIRON["BLOCK_FILE"])
      in_block = 0
      replaced = 0
      pending = ""
    }
    {
      line = $0
      if (in_block) {
        pending = pending line "\n"
        if (line == "# <<< spell <<<") {
          in_block = 0
          if (!replaced) {
            if (pending == block) {
              printf "%s", pending
            } else {
              printf "%s", block
            }
            replaced = 1
          }
          pending = ""
        }
        next
      }
      if (line == "# >>> spell >>>") {
        in_block = 1
        pending = line "\n"
        next
      }
      print
    }
    END {
      # An unterminated marker block is dropped so the fresh block below can
      # replace it with a valid one.
      if (!replaced) {
        printf "%s", block
      }
    }
  ' "$file" >"$tmp"; then
    if cmp -s "$tmp" "$file"; then
      rm -f "$tmp"
    elif cat "$tmp" >"$file"; then
      rm -f "$tmp"
    else
      warn "could not update $file"
      rm -f "$tmp"
      return 1
    fi
  else
    warn "could not update $file"
    rm -f "$tmp"
    return 1
  fi
  return 0
}

# ensure_block writes BLOCK into FILE, creating FILE first when needed.
ensure_block() {
  file="$1"
  block_file="$2"
  if [ ! -e "$file" ]; then
    if ! : >"$file" 2>/dev/null; then
      warn "could not create $file"
      return 1
    fi
  fi
  upsert_block "$file" "$block_file"
}

# insert_before_marker prints FILE with BLOCK_FILE inserted immediately before
# the first line equal to MARKER. When MARKER is absent the block is appended.
insert_before_marker() {
  file="$1"
  block_file="$2"
  marker="$3"
  BLOCK_FILE="$block_file" MARKER="$marker" awk '
    BEGIN {
      block = ""
      while ((getline line < ENVIRON["BLOCK_FILE"]) > 0) {
        block = block line "\n"
      }
      close(ENVIRON["BLOCK_FILE"])
      marker = ENVIRON["MARKER"]
      done = 0
    }
    {
      if (!done && $0 == marker) {
        printf "%s\n", block
        done = 1
      }
      print
    }
    END {
      if (!done) {
        printf "%s\n", block
      }
    }
  ' "$file"
}
# setup_zsh_autocomplete installs the optional zsh-autocomplete plugin and
# wires it into ~/.zshrc and ~/.zshenv so zsh shows live type-ahead
# suggestions as the user types, similar to PowerShell predictive
# IntelliSense. Failure is a warning; the native zsh tab menu installed by
# spell completion zsh still works without the plugin.
setup_zsh_autocomplete() {
  plugin_dir="$HOME_DIR/.zsh/zsh-autocomplete"
  plugin_file="$plugin_dir/zsh-autocomplete.plugin.zsh"
  if [ ! -f "$plugin_file" ]; then
    if ! command -v git >/dev/null 2>&1; then
      warn "git not found; skipping optional zsh-autocomplete live suggestions"
      return 1
    fi
    if ! mkdir -p "$(dirname "$plugin_dir")"; then
      warn "could not create $(dirname "$plugin_dir"); skipping zsh-autocomplete"
      return 1
    fi
    if ! git clone --depth 1 --quiet https://github.com/marlonrichert/zsh-autocomplete.git "$plugin_dir" >/dev/null 2>&1; then
      rm -rf "$plugin_dir"
      warn "could not install zsh-autocomplete; zsh tab completion still works"
      return 1
    fi
  fi
  # zsh-autocomplete initializes completion itself; skip_global_compinit=1 in
  # ~/.zshenv keeps the system compinit from running first.
  zshenv="$HOME_DIR/.zshenv"
  if ! grep -qs 'skip_global_compinit=1' "$zshenv"; then
    if [ -s "$zshenv" ] && [ -n "$(tail -c 1 "$zshenv" 2>/dev/null)" ]; then
      printf '\n' >>"$zshenv" || true
    fi
    if ! printf '%s\n' '# Added by spell for zsh-autocomplete.' 'skip_global_compinit=1' >>"$zshenv"; then
      warn "could not update $zshenv; zsh-autocomplete may not load correctly"
    fi
  fi
  zshrc="$HOME_DIR/.zshrc"
  if [ ! -e "$zshrc" ]; then
    if ! : >"$zshrc" 2>/dev/null; then
      warn "could not create $zshrc; skipping zsh-autocomplete"
      return 1
    fi
  fi
  if ! grep -qs 'zsh-autocomplete.plugin.zsh' "$zshrc"; then
    plugin_block="$(mktemp "${BLOCK_TMP}/zsh-autocomplete.XXXXXX")" || return 1
    cat >"$plugin_block" <<'EOF'
# >>> spell zsh-autocomplete >>>
if [ -f "$HOME/.zsh/zsh-autocomplete/zsh-autocomplete.plugin.zsh" ]; then
    source "$HOME/.zsh/zsh-autocomplete/zsh-autocomplete.plugin.zsh"
fi
# <<< spell zsh-autocomplete <<<
EOF
    ztmp="$(mktemp "$(dirname "$zshrc")/.spell.XXXXXX")" || {
      warn "could not create a temporary file for $zshrc"
      return 1
    }
    if insert_before_marker "$zshrc" "$plugin_block" '# >>> spell >>>' >"$ztmp"; then
      if cmp -s "$ztmp" "$zshrc"; then
        rm -f "$ztmp"
      elif cat "$ztmp" >"$zshrc"; then
        rm -f "$ztmp"
      else
        warn "could not update $zshrc"
        rm -f "$ztmp"
        return 1
      fi
    else
      warn "could not update $zshrc"
      rm -f "$ztmp"
      return 1
    fi
  fi
  return 0
}

# completion_valid rejects output that does not look like a completion script
# for SHELL. Older spell binaries treat "completion <shell>" as an unknown
# command and print unrelated text with exit status 0, so an exit status and a
# non-empty file are not enough to trust the output.
completion_valid() {
  shell="$1"
  file="$2"
  grep -qi 'spell' "$file" || return 1
  case "$shell" in
    bash|fish) grep -qi 'complete' "$file" || return 1 ;;
    zsh) grep -qi 'compdef' "$file" || return 1 ;;
    powershell) grep -qi 'Register-ArgumentCompleter' "$file" || return 1 ;;
    *) return 1 ;;
  esac
  return 0
}

# install_completion writes the completion script for SHELL to DEST. Failure
# is reported as a warning because older binaries do not support the
# completion command; the install still succeeds in that case.
install_completion() {
  shell="$1"
  dest="$2"
  parent="$(dirname "$dest")"
  if ! mkdir -p "$parent"; then
    warn "could not create $parent"
    return 1
  fi
  tmp_out="$(mktemp "$parent/.spell-completion.XXXXXX")" || {
    warn "could not create a temporary file in $parent"
    return 1
  }
  if "$INSTALL_DIR/spell" completion "$shell" >"$tmp_out" 2>/dev/null && [ -s "$tmp_out" ] && completion_valid "$shell" "$tmp_out"; then
    if mv "$tmp_out" "$dest"; then
      COMPLETION_SHELLS="$COMPLETION_SHELLS $shell"
      return 0
    fi
  fi
  rm -f "$tmp_out"
  warn "could not install $shell completion (run: $INSTALL_DIR/spell completion $shell)"
  return 1
}

# sha256_of_file prints the lowercase SHA-256 digest of FILE.
sha256_of_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  elif command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 "$1" | awk '{print $NF}'
  else
    echo "spell: no SHA-256 tool found (need sha256sum, shasum, or openssl)" >&2
    return 1
  fi
}

# checksum_for_file prints the SHA-256 digest recorded for NAME in SUMS, which
# uses the standard "<sha256>  <filename>" line format. A leading "*" binary
# marker in front of the filename, as printed by some sha256sum builds, is
# accepted too.
checksum_for_file() {
  awk -v name="$2" '{
    file = $2
    sub(/^\*/, "", file)
    if (file == name) { print $1; exit }
  }' "$1"
}

# verify_checksum SUMS FILE NAME checks FILE against the digest recorded for
# NAME in SUMS. It prints the reason on stderr and returns non-zero when the
# digest is missing or does not match.
verify_checksum() {
  expected="$(checksum_for_file "$1" "$3")"
  if [ -z "$expected" ]; then
    echo "spell: checksum for $3 is missing from SHA256SUMS.txt" >&2
    return 1
  fi
  actual="$(sha256_of_file "$2")"
  if [ "$actual" != "$expected" ]; then
    echo "spell: checksum mismatch for $3" >&2
    echo "  expected $expected" >&2
    echo "  actual   $actual" >&2
    return 1
  fi
  return 0
}

# install_predictor SUMS BASE installs SpellPredictor.psd1 and
# SpellPredictor.dll from BASE into $DATA_DIR/SpellPredictor. Both files are
# downloaded to a temporary directory and verified against SUMS before
# anything is written, so a missing asset or checksum mismatch never touches
# the destination. Each file is published from a temporary file in the
# destination directory, and write errors remove temporary files plus any
# directory created for the module. Returns non-zero on failure; callers warn
# and continue because older releases do not ship the module.
install_predictor() {
  sums="$1"
  base_url="$2"
  predictor_dir="$DATA_DIR/SpellPredictor"
  stage="$(mktemp -d 2>/dev/null)" || {
    warn "could not create a temporary directory for SpellPredictor"
    return 1
  }
  for name in SpellPredictor.psd1 SpellPredictor.dll; do
    if ! curl -fsSL "$base_url/$name" -o "$stage/$name" 2>/dev/null; then
      rm -rf "$stage"
      warn "SpellPredictor is not available in this release ($name); skipping predictive IntelliSense"
      return 1
    fi
    if ! verify_checksum "$sums" "$stage/$name" "$name"; then
      rm -rf "$stage"
      warn "could not verify $name; skipping predictive IntelliSense"
      return 1
    fi
  done

  created_dir=0
  if [ ! -d "$predictor_dir" ]; then
    if ! mkdir -p "$predictor_dir"; then
      rm -rf "$stage"
      warn "could not create $predictor_dir; skipping predictive IntelliSense"
      return 1
    fi
    created_dir=1
  fi
  for name in SpellPredictor.psd1 SpellPredictor.dll; do
    tmp_dest="$predictor_dir/.$name.tmp.$$"
    if ! cp "$stage/$name" "$tmp_dest" 2>/dev/null || ! mv -f "$tmp_dest" "$predictor_dir/$name" 2>/dev/null; then
      rm -f "$tmp_dest"
      rm -rf "$stage"
      if [ "$created_dir" = "1" ]; then
        rm -rf "$predictor_dir"
      fi
      warn "could not install $name into $predictor_dir; skipping predictive IntelliSense"
      return 1
    fi
  done
  rm -rf "$stage"
  return 0
}

# build_pwsh_block prints a complete marker block for the PowerShell 7
# profile. COMPLETION_PATH, when non-empty, is dot-sourced if present, and the
# install directory is prepended to the session PATH when missing. Paths are
# single-quoted for PowerShell so shell and PowerShell variables stay
# literal.
build_pwsh_block() {
  completion_path="${1:-}"
  dir="$(ps_sq_escape "$INSTALL_DIR")"
  printf '%s\n' '# >>> spell >>>'
  printf '%s\n' \
    "if ((\$env:PATH -split [IO.Path]::PathSeparator) -notcontains '$dir') { \$env:PATH = '$dir' + [IO.Path]::PathSeparator + \$env:PATH }"
  if [ -n "$completion_path" ]; then
    comp="$(ps_sq_escape "$completion_path")"
    printf '%s\n' "if (Test-Path '$comp') { . '$comp' }"
  fi
  printf '%s\n' '# <<< spell <<<'
}

# resolve_pwsh_profile prints the PowerShell 7 current user profile path,
# falling back to ~/.config/powershell/Microsoft.PowerShell_profile.ps1 when
# pwsh cannot report one.
resolve_pwsh_profile() {
  profile_path="$(pwsh -NoProfile -NonInteractive -Command '$PROFILE.CurrentUserCurrentHost' 2>/dev/null | tr -d '\r' | sed 's/^[[:space:]]*//; s/[[:space:]]*$//' | sed '/^$/d' | head -n 1)" || profile_path=""
  if [ -z "$profile_path" ]; then
    profile_path="$HOME_DIR/.config/powershell/Microsoft.PowerShell_profile.ps1"
  fi
  printf '%s' "$profile_path"
}

# append_list adds one line to a newline separated list variable.
append_list() {
  if [ -z "$1" ]; then
    printf '%s' "$2"
  else
    printf '%s\n%s' "$1" "$2"
  fi
}

os="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$os" in
  linux) os="linux" ;;
  darwin) os="darwin" ;;
  *)
    echo "spell: unsupported operating system: $os (use install.ps1 on Windows)" >&2
    exit 1
    ;;
esac

arch="$(uname -m)"
case "$arch" in
  x86_64|amd64) arch="amd64" ;;
  arm64|aarch64) arch="arm64" ;;
  *)
    echo "spell: unsupported architecture: $arch" >&2
    exit 1
    ;;
esac

if [ -z "$INSTALL_DIR" ]; then
  if [ -w /usr/local/bin ] 2>/dev/null; then
    INSTALL_DIR="/usr/local/bin"
  else
    INSTALL_DIR="$HOME/.local/bin"
  fi
fi
case "$INSTALL_DIR" in
  /*) ;;
  *) INSTALL_DIR="$PWD/$INSTALL_DIR" ;;
esac
while [ "$INSTALL_DIR" != "/" ] && [ "${INSTALL_DIR%/}" != "$INSTALL_DIR" ]; do
  INSTALL_DIR="${INSTALL_DIR%/}"
done

CURRENT_VERSION=""
if [ "$UPGRADE" = "1" ] || [ "$DOWNGRADE" = "1" ]; then
  CURRENT_VERSION="$(installed_version)"
  if [ -z "$CURRENT_VERSION" ]; then
    echo "spell: no existing spell installation found at $INSTALL_DIR/spell; run the installer without --upgrade or --downgrade" >&2
    exit 1
  fi
  if [ "$DOWNGRADE" = "1" ] && { [ -z "$VERSION" ] || [ "$VERSION" = "latest" ]; }; then
    echo "spell: --downgrade requires --version vX.Y.Z (or SPELL_VERSION)" >&2
    exit 2
  fi
fi

if [ -z "$VERSION" ]; then
  # Resolve the latest tag without requiring the API rate limit.
  VERSION="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest" | sed 's#.*/tag/##')"
fi
if [ -z "$VERSION" ] || [ "$VERSION" = "latest" ]; then
  echo "spell: could not resolve the latest release tag; pass --version vX.Y.Z" >&2
  exit 1
fi

if [ "$UPGRADE" = "1" ] || [ "$DOWNGRADE" = "1" ]; then
  cmp="$(version_cmp "$VERSION" "$CURRENT_VERSION")"
  if [ "$UPGRADE" = "1" ]; then
    if [ "$cmp" -le 0 ]; then
      if [ "$cmp" -eq 0 ]; then
        echo "spell is already up to date ($CURRENT_VERSION)."
        exit 0
      fi
      echo "spell: target $VERSION is older than installed $CURRENT_VERSION; use --downgrade --version $VERSION" >&2
      exit 1
    fi
    echo "Upgrading spell $CURRENT_VERSION -> $VERSION..."
  else
    if [ "$cmp" -ge 0 ]; then
      if [ "$cmp" -eq 0 ]; then
        echo "spell is already at $CURRENT_VERSION."
        exit 0
      fi
      echo "spell: target $VERSION is newer than installed $CURRENT_VERSION; use --upgrade" >&2
      exit 1
    fi
    echo "Downgrading spell $CURRENT_VERSION -> $VERSION..."
  fi
fi

asset="spell_${VERSION}_${os}_${arch}.tar.gz"
base="https://github.com/$REPO/releases/download/$VERSION"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

echo "Downloading $asset ($VERSION)..."
curl -fsSL "$base/$asset" -o "$tmp/$asset"
curl -fsSL "$base/SHA256SUMS.txt" -o "$tmp/SHA256SUMS.txt"

echo "Verifying checksum..."
if ! verify_checksum "$tmp/SHA256SUMS.txt" "$tmp/$asset" "$asset"; then
  exit 1
fi

tar -xzf "$tmp/$asset" -C "$tmp"
mkdir -p "$INSTALL_DIR"
install -m 0755 "$tmp/spell" "$INSTALL_DIR/spell" 2>/dev/null || {
  cp "$tmp/spell" "$INSTALL_DIR/spell"
  chmod 0755 "$INSTALL_DIR/spell"
}

echo "Installed $INSTALL_DIR/spell ($VERSION)"

# The remaining steps only make sense with a home directory.
HOME_DIR="${HOME:-}"
if [ -z "$HOME_DIR" ] || [ ! -d "$HOME_DIR" ]; then
  warn "HOME is not set or does not exist; skipping PATH and completion setup"
  warn "add this to your shell profile manually: export PATH=\"$INSTALL_DIR:\$PATH\""
  echo "Next: spell list, then spell add gh docker aws"
  exit 0
fi

shell_name=""
if [ -n "${SHELL:-}" ]; then
  shell_name="${SHELL##*/}"
fi

bash_in_use=0
if [ "$shell_name" = "bash" ] || [ -f "$HOME_DIR/.bashrc" ]; then
  bash_in_use=1
fi
zsh_in_use=0
if [ "$shell_name" = "zsh" ] || [ -f "$HOME_DIR/.zshrc" ]; then
  zsh_in_use=1
fi
fish_in_use=0
if [ "$shell_name" = "fish" ] || [ -d "$HOME_DIR/.config/fish" ]; then
  fish_in_use=1
fi

DATA_DIR="$HOME_DIR/.local/share/spell"
COMPLETION_SHELLS=""
bash_completion="$DATA_DIR/completion.bash"
zsh_completion="$DATA_DIR/completion.zsh"
fish_completion="$HOME_DIR/.config/fish/completions/spell.fish"
powershell_completion="$DATA_DIR/completion.ps1"
PWSH_OK=0
PWSH_VERSION=""
PWSH_PROFILE=""
PWSH_PROFILE_OK=0
PREDICTOR_STATE=""
ZSH_AUTOCOMPLETE_STATE=""

if [ -z "$NO_COMPLETION" ]; then
  # PowerShell 7.2+ supports PSReadLine predictive IntelliSense through the
  # SpellPredictor module. Older pwsh versions and no pwsh at all are skipped.
  if command -v pwsh >/dev/null 2>&1; then
    pwsh_version="$(pwsh -NoProfile -NonInteractive -Command '$PSVersionTable.PSVersion.ToString()' 2>/dev/null | tr -d '\r' | sed 's/^[[:space:]]*//; s/[[:space:]]*$//' | sed '/^$/d' | head -n 1)" || pwsh_version=""
    case "$pwsh_version" in
      *.*)
        pwsh_major="${pwsh_version%%.*}"
        pwsh_rest="${pwsh_version#*.}"
        pwsh_minor="${pwsh_rest%%.*}"
        case "$pwsh_major:$pwsh_minor" in
          *[!0-9:]*|:*|*:) ;;
          *)
            if [ "$pwsh_major" -gt 7 ] || { [ "$pwsh_major" -eq 7 ] && [ "$pwsh_minor" -ge 2 ]; }; then
              PWSH_OK=1
              PWSH_VERSION="$pwsh_version"
            fi
            ;;
        esac
        ;;
    esac
  fi
  if mkdir -p "$DATA_DIR"; then
    install_completion bash "$bash_completion" || true
    install_completion zsh "$zsh_completion" || true
    if [ "$fish_in_use" = "1" ]; then
      install_completion fish "$fish_completion" || true
    fi
    if [ "$PWSH_OK" = "1" ]; then
      if [ -n "$NO_PREDICTOR" ]; then
        PREDICTOR_STATE="skipped"
        echo "SpellPredictor predictive IntelliSense was skipped (SPELL_NO_PREDICTOR is set)."
      else
        if install_predictor "$tmp/SHA256SUMS.txt" "$base"; then
          PREDICTOR_STATE="installed"
          echo "Installed SpellPredictor module in $DATA_DIR/SpellPredictor."
        else
          PREDICTOR_STATE="failed"
        fi
      fi
      install_completion powershell "$powershell_completion" || true
    fi
  else
    warn "could not create $DATA_DIR; skipping shell completion"
    DATA_DIR=""
  fi
fi

RC_FILES=""
BLOCK_TMP="$(mktemp -d)"
trap 'rm -rf "$tmp" "$BLOCK_TMP"' EXIT

if [ -z "$NO_MODIFY_PATH" ]; then
  # ~/.profile is read by POSIX login shells, including sh, dash, bash, and
  # zsh (zsh also reads ~/.zprofile, but ~/.profile is still a safe fallback).
  profile="$HOME_DIR/.profile"
  if build_sh_block "" >"$BLOCK_TMP/profile"; then
    if ensure_block "$profile" "$BLOCK_TMP/profile"; then
      RC_FILES="$(append_list "$RC_FILES" "$profile")"
    fi
  fi

  if [ "$bash_in_use" = "1" ]; then
    bash_rc="$HOME_DIR/.bashrc"
    bash_source=""
    if [ -n "$DATA_DIR" ] && [ -z "$NO_COMPLETION" ] && [ -f "$bash_completion" ]; then
      bash_source='$HOME/.local/share/spell/completion.bash'
    fi
    if build_sh_block "$bash_source" >"$BLOCK_TMP/bash"; then
      if ensure_block "$bash_rc" "$BLOCK_TMP/bash"; then
        RC_FILES="$(append_list "$RC_FILES" "$bash_rc")"
      fi
    fi
  fi

  if [ "$zsh_in_use" = "1" ]; then
    zsh_rc="$HOME_DIR/.zshrc"
    if [ -z "$NO_COMPLETION" ] && [ -z "$NO_ZSH_AUTOCOMPLETE" ]; then
      if setup_zsh_autocomplete; then
        ZSH_AUTOCOMPLETE_STATE="installed"
      else
        ZSH_AUTOCOMPLETE_STATE="failed"
      fi
    elif [ -n "$NO_ZSH_AUTOCOMPLETE" ]; then
      ZSH_AUTOCOMPLETE_STATE="skipped"
    fi
    zsh_source=""
    if [ -n "$DATA_DIR" ] && [ -z "$NO_COMPLETION" ] && [ -f "$zsh_completion" ]; then
      zsh_source='$HOME/.local/share/spell/completion.zsh'
    fi
    if build_sh_block "$zsh_source" >"$BLOCK_TMP/zsh"; then
      if ensure_block "$zsh_rc" "$BLOCK_TMP/zsh"; then
        RC_FILES="$(append_list "$RC_FILES" "$zsh_rc")"
      fi
    fi
  fi

  if [ "$fish_in_use" = "1" ]; then
    fish_rc="$HOME_DIR/.config/fish/config.fish"
    if mkdir -p "$(dirname "$fish_rc")" 2>/dev/null; then
      if build_fish_block >"$BLOCK_TMP/fish"; then
        if ensure_block "$fish_rc" "$BLOCK_TMP/fish"; then
          RC_FILES="$(append_list "$RC_FILES" "$fish_rc")"
        fi
      fi
    else
      warn "could not create $(dirname "$fish_rc"); skipping fish PATH setup"
    fi
  fi

  if [ "$PWSH_OK" = "1" ] && [ -n "$DATA_DIR" ] && [ -f "$powershell_completion" ]; then
    PWSH_PROFILE="$(resolve_pwsh_profile)"
    if [ -n "$PWSH_PROFILE" ]; then
      pwsh_profile_dir="$(dirname "$PWSH_PROFILE")"
      if mkdir -p "$pwsh_profile_dir" 2>/dev/null; then
        if build_pwsh_block "$powershell_completion" >"$BLOCK_TMP/pwsh"; then
          if ensure_block "$PWSH_PROFILE" "$BLOCK_TMP/pwsh"; then
            RC_FILES="$(append_list "$RC_FILES" "$PWSH_PROFILE")"
            PWSH_PROFILE_OK=1
          fi
        fi
      else
        warn "could not create $pwsh_profile_dir; skipping PowerShell profile setup"
      fi
    else
      warn "could not resolve the PowerShell 7 profile path; skipping PowerShell profile setup"
    fi
  fi
fi

if [ -n "$NO_MODIFY_PATH" ]; then
  echo "PATH was not modified (SPELL_NO_MODIFY_PATH is set)."
  case ":$PATH:" in
    *":$INSTALL_DIR:"*) echo "$INSTALL_DIR is already on PATH." ;;
    *) echo "Add it to your PATH: export PATH=\"$INSTALL_DIR:\$PATH\"" ;;
  esac
else
  if [ -n "$RC_FILES" ]; then
    echo "PATH configured for new shells in:"
    printf '%s\n' "$RC_FILES" | while IFS= read -r rc_line; do
      if [ -n "$rc_line" ]; then
        echo "  $rc_line"
      fi
    done
  else
    echo "PATH was not updated; add this to your shell profile:"
    echo "  export PATH=\"$INSTALL_DIR:\$PATH\""
  fi
  case ":$PATH:" in
    *":$INSTALL_DIR:"*) echo "$INSTALL_DIR is already on PATH in this session." ;;
  esac
fi

if [ -n "$NO_COMPLETION" ]; then
  echo "Shell completion was skipped (SPELL_NO_COMPLETION is set)."
  echo "PowerShell completion and SpellPredictor predictive IntelliSense were skipped."
elif [ -n "$COMPLETION_SHELLS" ]; then
  echo "Installed shell completion for:${COMPLETION_SHELLS}"
else
  echo "Shell completion was not installed."
fi

if [ -n "$NO_COMPLETION" ]; then
  :
elif [ "$PWSH_OK" = "1" ]; then
  case "$PREDICTOR_STATE" in
    installed)
      echo "PowerShell $PWSH_VERSION with PSReadLine 2.2.2+ gets live predictive suggestions from SpellPredictor:"
      echo "  navigate and accept with Tab/Right/Up/Down; press F2 to switch between the dropdown list and inline ghost text."
      ;;
    skipped)
      echo "SpellPredictor predictive IntelliSense was skipped (SPELL_NO_PREDICTOR is set); PowerShell 7.2+ keeps tab completion."
      ;;
    *)
      echo "SpellPredictor predictive IntelliSense was not installed; PowerShell 7.2+ keeps tab completion."
      ;;
  esac
  if [ -n "$NO_MODIFY_PATH" ]; then
    if [ -f "$powershell_completion" ]; then
      echo "PowerShell profile was not modified (SPELL_NO_MODIFY_PATH is set); source $powershell_completion from your pwsh profile manually."
    else
      echo "PowerShell profile was not modified (SPELL_NO_MODIFY_PATH is set)."
    fi
  elif [ "$PWSH_PROFILE_OK" = "1" ]; then
    echo "PowerShell 7 profile configured: $PWSH_PROFILE"
  elif [ -f "$powershell_completion" ]; then
    echo "PowerShell 7 profile was not updated; source $powershell_completion from your pwsh profile manually."
  else
    echo "PowerShell 7 profile was not updated because PowerShell completion was not installed."
  fi
fi

if [ -n "$ZSH_AUTOCOMPLETE_STATE" ]; then
  case "$ZSH_AUTOCOMPLETE_STATE" in
    installed)
      echo "zsh-autocomplete installed: zsh shows live suggestions as you type, like PowerShell predictive IntelliSense."
      ;;
    skipped)
      echo "zsh-autocomplete live suggestions were skipped (SPELL_NO_ZSH_AUTOCOMPLETE is set); zsh keeps tab completion."
      ;;
    *)
      echo "zsh-autocomplete live suggestions were not installed; zsh keeps tab completion."
      ;;
  esac
fi

echo "Restart your shell or open a new terminal, then run: spell list"
echo "Next: spell add gh docker aws"
