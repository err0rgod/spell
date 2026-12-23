#!/usr/bin/env sh
# Install the spell CLI on Linux or macOS.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/err0rgod/spell/master/scripts/install.sh | sh
#   ./install.sh [--version v1.0.0] [--dir /usr/local/bin]
#
# Environment:
#   SPELL_VERSION          release tag to install (default: latest)
#   SPELL_INSTALL_DIR      install directory (default: /usr/local/bin if
#                          writable, otherwise $HOME/.local/bin)
#   SPELL_NO_MODIFY_PATH   set to a non-empty value to skip PATH and shell
#                          rc updates
#   SPELL_NO_COMPLETION    set to a non-empty value to skip shell completion
#
# The installer adds the install directory to PATH in ~/.profile and in the
# rc files of detected shells, and installs completion for bash, zsh, and
# fish.
set -eu

REPO="err0rgod/spell"
VERSION="${SPELL_VERSION:-}"
INSTALL_DIR="${SPELL_INSTALL_DIR:-}"
NO_MODIFY_PATH="${SPELL_NO_MODIFY_PATH:-}"
NO_COMPLETION="${SPELL_NO_COMPLETION:-}"

while [ $# -gt 0 ]; do
  case "$1" in
    --version)
      VERSION="${2:-}"
      shift 2
      ;;
    --dir)
      INSTALL_DIR="${2:-}"
      shift 2
      ;;
    -h|--help)
      sed -n '2,18p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

warn() {
  echo "spell: warning: $*" >&2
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

if [ -z "$VERSION" ]; then
  # Resolve the latest tag without requiring the API rate limit.
  VERSION="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest" | sed 's#.*/tag/##')"
fi
if [ -z "$VERSION" ] || [ "$VERSION" = "latest" ]; then
  echo "spell: could not resolve the latest release tag; pass --version vX.Y.Z" >&2
  exit 1
fi

asset="spell_${VERSION}_${os}_${arch}.tar.gz"
base="https://github.com/$REPO/releases/download/$VERSION"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

echo "Downloading $asset ($VERSION)..."
curl -fsSL "$base/$asset" -o "$tmp/$asset"
curl -fsSL "$base/SHA256SUMS.txt" -o "$tmp/SHA256SUMS.txt"

echo "Verifying checksum..."
expected="$(grep "  $asset\$" "$tmp/SHA256SUMS.txt" | awk '{print $1}')"
if [ -z "$expected" ]; then
  echo "spell: checksum for $asset is missing from SHA256SUMS.txt" >&2
  exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then
  actual="$(sha256sum "$tmp/$asset" | awk '{print $1}')"
else
  actual="$(shasum -a 256 "$tmp/$asset" | awk '{print $1}')"
fi
if [ "$actual" != "$expected" ]; then
  echo "spell: checksum mismatch for $asset" >&2
  echo "  expected $expected" >&2
  echo "  actual   $actual" >&2
  exit 1
fi

tar -xzf "$tmp/$asset" -C "$tmp"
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

if [ -z "$NO_COMPLETION" ]; then
  if mkdir -p "$DATA_DIR"; then
    install_completion bash "$bash_completion" || true
    install_completion zsh "$zsh_completion" || true
    if [ "$fish_in_use" = "1" ]; then
      install_completion fish "$fish_completion" || true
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
elif [ -n "$COMPLETION_SHELLS" ]; then
  echo "Installed shell completion for:${COMPLETION_SHELLS}"
else
  echo "Shell completion was not installed."
fi

echo "Restart your shell or open a new terminal, then run: spell list"
echo "Next: spell add gh docker aws"
