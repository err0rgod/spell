# Spell reference

This is the detailed reference manual for Spell: full CLI behavior, JSON output shapes, shell completion internals, tool packs and signing, cast policy, server-hosted cast, spellbook generation, indexed tool coverage, and repository layout.

For the landing page, demo video, and quick install, see the [README](../README.md).

Spell is a command companion for terminal tools. Programmatically generated
per-tool SQLite spellbook packs power deterministic offline search,
token-aware autocomplete, and an optional grounded "cast" agent that can run
validated commands.

```
spell "undo last commit"          deterministic search across every installed tool
spell git commit --amend          command anatomy for the exact command
spell cast "deploy my app"        grounded proposal, validated against the spellbook
spell cast "rollback" -r          proposal + guarded execution with confirmation
spell completion bash             print the shell completion script for your shell
spell                             interactive mode with inline ghost-text completion
                                  and a suggestion dropdown
```

## Why Spell

- **One source of truth.** Every command, flag, and example shown to a user or
  an agent comes from a generated SQLite spellbook pack, built from real CLI
  help and models by per-tool adapters. Nothing is invented.
- **Lookup is deterministic and offline.** Search, autocomplete, and the web
  CLI never calls an LLM or the network. FTS5 plus deterministic rescoring,
  an intent lexicon, and bounded typo correction produce stable results across
  every installed pack.
- **Network use is explicit.** `spell add` and `spell update` download verified
  tool packs (or install from a local source directory), `spell update` also
  downloads and verifies a newer Spell binary release unless a local pack source
  is used, and `spell cast "goal"` retrieves spellbook entries, asks an
  OpenAI-compatible model to choose among them, and rejects any command that is
  not grounded in the retrieved entries. Search and lookup never call the
  network. Cast uses the hosted server at `https://spell.nirbhay.me` (with the
  server-held provider key) by default when no local API key is configured, and
  everything else works offline.
- **Execution is guarded.** Commands run as argv, never through a shell, and
  only after display plus confirmation. Destructive commands require typing
  `yes` interactively, and `--yes` never allows a destructive command unless
  `--allow-destructive` is also passed.

## Install and build

`spell` is a single static binary with no runtime dependencies. Prebuilt
binaries are published for every release:

| OS | Architectures | Archive |
| --- | --- | --- |
| Linux | amd64, arm64 | `spell_<tag>_linux_<arch>.tar.gz` |
| macOS | amd64 (Intel), arm64 (Apple Silicon) | `spell_<tag>_darwin_<arch>.tar.gz` |
| Windows | amd64, arm64 | `spell_<tag>_windows_<arch>.zip` |

### One-line installers

Linux and macOS (POSIX shell). The script checks the SHA-256 checksum from
`SHA256SUMS.txt` before installing to `/usr/local/bin`, or `~/.local/bin` when
`/usr/local/bin` is not writable:

```
curl -fsSL https://raw.githubusercontent.com/spell-cli/spell/master/scripts/install.sh | sh
```

Pass `--upgrade` to update an existing install to the latest release, or
`--upgrade --version vX.Y.Z` to upgrade to a specific newer release.
`--downgrade --version vX.Y.Z` installs an explicit older release. The
installer refuses to move backwards with `--upgrade`, refuses to move forwards
with `--downgrade`, and reports when the install is already at the requested
version. Pass `--version vX.Y.Z` or `--dir DIR` to pin a release or location.
The script is also published as a release asset. It writes bash, zsh, and fish completion
under `~/.local/share/spell`. When PowerShell 7.2 or newer (`pwsh`) is on PATH,
it also installs `completion.ps1` and the `SpellPredictor` module there and
adds a `# >>> spell >>>` block to the PowerShell 7 current user profile that
prepends the install directory to PATH and dot-sources `completion.ps1`. Set
`SPELL_NO_MODIFY_PATH`, `SPELL_NO_COMPLETION`, or `SPELL_NO_PREDICTOR` to a
non-empty value to skip PATH and rc updates (including the pwsh profile), all
shell completion (including PowerShell completion and the predictor), or only
the predictor module.

Windows (PowerShell). Verifies `SHA256SUMS.txt`, installs to
`%LOCALAPPDATA%\Programs\spell`, and adds that directory to the user PATH:

```
irm https://raw.githubusercontent.com/spell-cli/spell/master/scripts/install.ps1 | iex
```

Pass `-Upgrade` to update an existing install to the latest release, or
`-Upgrade -Version vX.Y.Z` to upgrade to a specific newer release.
`-Downgrade -Version vX.Y.Z` installs an explicit older release; `-Downgrade`
without a version, or with a version that is not older, fails. When the
installer replaces a running binary it stops only background
`spell complete --serve` daemons so the executable is not locked. Pass
`-Version vX.Y.Z` or `-Dir DIR` when calling the script directly. The
installer writes `completion.ps1` and `SpellPredictor\SpellPredictor.psd1`
plus `SpellPredictor.dll` into the install directory and adds a
`# >>> spell >>>` block to the current user's profile that dot-sources
`completion.ps1`. When PowerShell 7.2 or newer (`pwsh`) is installed, the same
block is added to the PowerShell 7 current user profile; otherwise the
predictor files are installed for future use and no pwsh profile is changed.
`-NoPath`, `-NoCompletion`, and `-NoPredictor` (or `SPELL_NO_MODIFY_PATH`,
`SPELL_NO_COMPLETION`, `SPELL_NO_PREDICTOR`) skip the corresponding steps;
`-NoCompletion` also skips the predictor module. Releases without predictor
assets still install: the installer warns, skips the module, and continues.

The installer `--upgrade` and `--downgrade` flags remain supported as an
alternative to `spell update`, which updates the Spell binary itself and
refreshes installed packs from inside Spell; see [Tool packs](#tool-packs).

### Shell completion

`spell completion <shell>` prints a completion script for `bash`, `zsh`,
`fish`, or `powershell` (`pwsh` is accepted as an alias for `powershell`).
The scripts are deterministic and offline: they call
`spell complete --line L --cursor N --plain` locally, which prints one
candidate per line (no display path or descriptions).

`spell <TAB>` completes installed tool names, `spell git comm<TAB>` completes
commands, and `spell git commit --a<TAB>` completes flags. Enable it per shell:

Bash (add to `~/.bashrc`):

```
eval "$(spell completion bash)"
```

Zsh (add to `~/.zshrc` after `compinit`):

```
eval "$(spell completion zsh)"
```

Fish:

```
spell completion fish > ~/.config/fish/completions/spell.fish
```

PowerShell (add to your `$PROFILE`):

```
spell completion powershell | Out-String | Invoke-Expression
```

The one-line installers (`scripts/install.sh` and `scripts/install.ps1`) add
the install directory to PATH and set up shell completion automatically,
including PowerShell 7.2+ predictive IntelliSense when `pwsh` is available.

#### Zsh live suggestions

With zsh, `install.sh` also installs the optional
[zsh-autocomplete](https://github.com/marlonrichert/zsh-autocomplete) plugin
when `git` is available, so suggestions appear live as you type in a navigable
list, matching PowerShell's predictive dropdown. The plugin lives in
`~/.zsh/zsh-autocomplete`; the installer adds `skip_global_compinit=1` to
`~/.zshenv` and sources the plugin in `~/.zshrc` before the spell block. Each
candidate is displayed as the full command line it would produce (for example
`spell git commit`), one per line, with Up/Down selection and Tab to accept.
The typed prefix is highlighted bright cyan like PowerShell predictive
IntelliSense unless `NO_COLOR` is set. Set `SPELL_NO_ZSH_AUTOCOMPLETE` to skip
the plugin; native zsh Tab completion
from `spell completion zsh` still works without it, and the completion script
runs `compinit` automatically when needed.

Run `spell quiet on` (or set `SPELL_QUIET=1`) to limit live suggestions to
command lines that start with the word `spell`. In quiet mode
zsh-autocomplete stays silent for other commands, including directories and
unrelated shell commands, while `spell ...` lines keep the live list.

#### PowerShell predictive IntelliSense

Windows PowerShell 5.1 with PSReadLine 2.0 keeps tab completion:
`spell git comm<TAB>` lists or cycles completions.

PowerShell 7.2 or newer with PSReadLine 2.2.2 or newer also gets predictive
IntelliSense from the installed `SpellPredictor` module. Suggestions appear as
you type in PSReadLine's dropdown list view: Up/Down cycles suggestions,
Tab/Right accepts a suggestion, and Enter accepts the selected suggestion.
F2 switches to `InlineView` for transparent inline ghost text. PSReadLine
shows one view at a time, not both simultaneously. `spell completion powershell`
loads `SpellPredictor` automatically when the module is next to
`completion.ps1`, next to the `spell` binary, or in `SPELL_PREDICTOR_DIR`.
The Windows installer places it in `<install dir>\SpellPredictor` next to
`completion.ps1`; `install.sh` places it in
`~/.local/share/spell/SpellPredictor` next to `completion.ps1`. The completion
script is safe without the module and keeps tab completion if loading fails.

The installers set this up automatically; use `-NoPredictor` or
`SPELL_NO_PREDICTOR` (and `SPELL_NO_COMPLETION`, which skips all completion) to
opt out of the module. Set `SPELL_NO_PREDICTION` to a non-empty value to
disable predictive IntelliSense in the completion script at runtime, and set
`SPELL_PSREADLINE_VIEW=InlineView` to start in the inline ghost-text view
instead of the dropdown list.

On spell command lines, Tab accepts the top suggestion even if the predictor
is still warming up; it completes through `spell complete` instead of falling
back to PowerShell's filesystem and directory completion. Run `spell quiet on`
(or set `SPELL_QUIET=1`) to show only spell suggestions on spell lines and use
normal PowerShell completion everywhere else; quiet mode sets
`PredictionSource` to `Plugin` instead of `HistoryAndPlugin` so unrelated
history suggestions do not appear. `spell quiet off` restores the default.

Linux and macOS: bash, zsh, and fish tab completion works via
`spell completion <shell>` or the `install.sh` setup. PowerShell 7.2+ on Linux
and macOS works too when `pwsh` is on PATH: `install.sh` installs
`~/.local/share/spell/completion.ps1` and `SpellPredictor`, then adds the
PATH and completion block to the pwsh current user profile. Bash and fish
prompts do not provide PSReadLine-style as-you-type prediction; for
simultaneous inline ghost text and a dropdown list, run `spell` interactive
mode anywhere.

### From source

Requirements: Go 1.26 or newer. Cross-compilation needs no toolchain, because
the SQLite driver is pure Go (`CGO_ENABLED=0`):

```
go build ./cmd/spell                          # build for the current platform
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -o spell-mac ./cmd/spell
go test ./...                                 # run the full test suite
```

The spell binary embeds the pack manifest and the small bootstrap packs (git and
curl by default). Larger tools are installed on demand with `spell add`; see
[Tool packs](#tool-packs). Bootstrap packs are extracted to
`os.UserCacheDir()/spell/bootstrap` and update with the spell binary.

Environment overrides:

| Variable | Effect |
| --- | --- |
| `SPELL_PACKS_DIR` | installed packs directory (default `os.UserConfigDir()/spell/packs`) |
| `SPELL_PACKS_URL` | pack source URL or local directory (default `https://github.com/spell-cli/spell/releases/latest/download`); HTTP sources also serve binary assets and `SHA256SUMS.txt` for `spell update`, while local directories skip binary self-update by default and fail with exit 2 if `--upgrade`, `--downgrade`, or `--to` is passed |
| `SPELL_PACK_PUBLIC_KEY` | optional Ed25519 public key (base64, hex, or PEM) that enables `packs.json.sig` verification and overrides the embedded key |
| `SPELL_SPELLBOOK` | path to one SQLite database for development; bypasses installed and bootstrap packs |
| `SPELL_QUIET` | boolean override for quiet suggestions (same as `spell quiet on` or `off`) |

## Command line

| Invocation | Behavior |
| --- | --- |
| `spell` | interactive TUI with inline ghost-text autocomplete and a suggestion dropdown |
| `spell "query"` | deterministic search (use quotes for multiword queries) |
| `spell git commit --amend` | full anatomy for one command; trailing operands resolve the longest known command path, for example `spell docker container attach mycontainer` |
| `spell cast "goal"` | grounded proposal from the cast agent |
| `spell cast "goal" -r` | display, confirm, then run proposed commands |
| `spell list` | list bootstrap, installed, and available tool packs |
| `spell add <tool>...` | download, verify, and install tool packs from the pack source |
| `spell remove <tool>...` | remove installed packs (bootstrap packs cannot be removed) |
| `spell update [tool...]` | update the Spell binary and refresh installed packs (all when omitted; only named installed packs when given) |
| `spell tool <tool>` | overview of one installed tool: groups and commands |
| `spell complete --line L --cursor N` | completion suggestions for a partial command line |
| `spell complete --line L --cursor N --plain` | one completion candidate per line, for shell scripts |
| `spell completion <shell>` | print a completion script: `bash`, `zsh`, `fish`, or `powershell` |
| `spell quiet [on|off]` | show or set quiet mode (live suggestions only for lines starting with `spell`) |

In the interactive prompt (`spell` with no arguments), the selected suggestion
is shown as dim ghost text after the cursor and all matching commands or flags
are listed in a dropdown below the input. Tab or Right accepts the selected
suggestion, Up/Down moves through the dropdown (or command history when there
are fewer than two suggestions), Esc dismisses suggestions, and Enter runs the
lookup.

Search shows an example command (or a usage line when no example is
documented) under the top three hits. When no candidate clearly matches the
query, search prints `No matching commands` and suggests `spell cast` instead
of returning weak matches.

Flags are parsed anywhere on the line:

- `-a`, `--cast`: alias for cast.
- `-r`, `--run`: run proposed commands after display and confirmation.
- `--yes`: assume yes for non-destructive commands.
- `--allow-destructive`: additionally permit destructive commands under `--yes`.
- `-t/--tool ID`, `-n/--limit N`: search controls.
- `--json`: JSON output for search, `spell list`, `spell add`, `spell tool`,
  `spell complete`, exact command lookups (`spell gh pr create --json`), and
  `spell cast --json`.
- `--source URL_OR_DIR`: pack source for `add` and `update`; overrides
  `SPELL_PACKS_URL`. Local directories skip the `spell update` binary
  self-update with a note and only refresh packs by default; explicitly
  combining a local source with `--upgrade`, `--downgrade`, or `--to` fails
  with an error (exit 2). For HTTP release sources binary assets come from the
  same source and are pinned to the target `--to` tag when one is selected;
  custom HTTP sources must publish the release binary archives and
  `SHA256SUMS.txt` alongside `packs.json` and the pack files, otherwise
  `spell update` fails and you should use the default release source or a local
  source directory.
- `--upgrade`, `--downgrade`, `--to TAG`: control the `spell update` binary
  update. `--upgrade` allows only a forward update to the latest release or a
  newer or equal `--to TAG`; `--downgrade` requires `--to TAG` and installs
  only an older release. `--to` takes a value and is valid only with
  `--upgrade` or `--downgrade`; `--to` alone is invalid.
- `--plain`: with `spell complete`, print one candidate token per line for
  shell completion scripts; cannot be combined with `--json`.

### JSON output

Every command above has a stable JSON shape for scripts and for the hosted
`spellweb` server, which drives this binary as a subprocess:

```json
// spell --json -n 5 "undo last commit": array of hits
[{"entry_id": "git:reset", "tool": "git", "tool_name": "git",
  "path": ["reset"], "summary": "Set `HEAD` or the index to a known state",
  "score": 136.4, "example": "git reset --soft HEAD~1",
  "synopsis": "git reset [--soft | --mixed | --hard] [<commit>]"}]

// spell gh pr create --json: one full Entry object
{"id": "gh:pr:create", "tool": "gh", "path": ["pr", "create"], "summary": "...",
 "synopsis": "...", "args": [...], "flags": [...], "examples": [...],
 "risk_hints": [...], "source_ref": "..."}

// spell tool gh --json: tool overview
{"tool": {"id": "gh", "name": "gh", "version": "2.106.0", ...},
 "groups": [{"name": "pr", "count": 12}, ...], "entries": [/* full entries */]}

// spell complete --line "git com" --cursor 7 --json: suggestions
[{"text": "commit", "append": "mit", "display": "git commit",
  "description": "Record changes to the repository", "kind": "command", "entry_id": "git:commit"}]

// spell cast --json "undo last commit": grounded proposal
{"goal": "undo last commit",
 "proposals": [{"argv": ["git", "commit", "--amend"], "explanation": "...",
                "entry_id": "git:commit", "tool": "git", "risk_hints": [], "destructive": false}],
 "note": "", "retrieved": 20, "model": "deepseek-v4.1-flash:free"}
```

With `--json`, `spell cast` prints `{"error": "..."}` on stdout and exits
non-zero on failure. `--run` cannot be combined with `--json`; JSON output is
proposal-only.

## Tool packs

The spellbook is split into one SQLite pack per tool. The binary embeds only
`git` and `curl` as bootstrap packs; everything else is available from the pack
source and installed on demand.

```
spell list                                  # bootstrap, installed, and available packs
spell add gh docker aws                     # install packs by tool ID or name
spell add gh --source ./packs-source        # install from a local directory with packs.json
spell update                                # update the Spell binary and all installed packs
spell update gh docker                      # update the Spell binary and refresh named packs
spell update --upgrade                      # forward update the binary if newer, then refresh installed packs
spell update --upgrade --to v1.8.2          # upgrade the Spell binary to a newer release tag
spell update --downgrade --to v1.8.0        # downgrade the Spell binary to an older release tag
spell remove docker                         # remove an installed pack
```

A local source directory must contain `packs.json` and the `.db.gz` pack files
at its top level, the same layout published in GitHub release assets. `spell
add` and `spell update` verify each pack's SHA-256, size, schema version, and
single advertised tool before installing it; packs already current at the
source are skipped, and bootstrap packs are never downloaded or removed.

`spell update` updates the Spell binary itself to the latest release when a
newer one exists, reports `spell is already up to date (vX.Y.Z).` when current,
and refreshes all installed packs. `spell update [tool...]` updates the binary
the same way and refreshes only the named installed packs. Bootstrap packs
(`git` and `curl`) update with the binary.

`--upgrade` explicitly allows only a forward binary update to the latest
release, or to a newer or equal `--to TAG` target such as `--upgrade --to
v1.8.2`. A target older than the installed version fails and tells the user to
use `--downgrade --to`; when the requested target equals the installed version,
Spell reports that it is already at that version. `--upgrade` still refreshes
installed packs. `--downgrade` requires `--to vX.Y.Z` and installs only an
older release; a target newer than the installed version fails, and when the
target equals the installed version Spell reports that it is already at that
version. `--downgrade` still refreshes installed packs. `--to` without
`--upgrade` or `--downgrade` is invalid.

Binary updates download the release archive for the current OS and
architecture, verify it against `SHA256SUMS.txt`, and safely replace the
running executable. On Windows the old executable is replaced by a best-effort
`.old` backup; stale `.old` and `.old.*` backups are cleaned on the next
update, and a still-running old process may hold its backup until it exits.
`--source` and `SPELL_PACKS_URL` select the pack source: a local directory
skips binary self-update with a note and updates only packs by default, while
explicitly passing `--upgrade`, `--downgrade`, or `--to` with a local source
fails with an error (exit 2). An HTTP release source also serves the binary
assets, pinned to the selected target tag when one is given. Custom HTTP release
sources must publish the release binary archives and `SHA256SUMS.txt` alongside
`packs.json` and the pack files; a custom HTTP source that served only packs
will fail `spell update`, so use the default release source or a local source
directory instead.

### Pack manifest signature

Pack sources may also publish `packs.json.sig`, a base64-encoded 64-byte
Ed25519 signature over the raw `packs.json` bytes. Verification is optional
and backward compatible:

- No public key configured (the default): installs use the existing SHA-256,
  size, schema, and single-tool checks only; any `packs.json.sig` is ignored.
- Public key configured: the manifest is fetched and its signature checked
  before JSON parsing, both for local directories and HTTP sources. A missing
  `packs.json.sig` or a signature that does not match the manifest or key
  fails the install.
- The public key comes from `SPELL_PACK_PUBLIC_KEY` (base64 raw 32 bytes, hex,
  or PEM) or, when the variable is unset, from the optional embedded
  `spellbookdata.PackPublicKey` (`-ldflags "-X
  spell/spellbookdata.PackPublicKey=<key>"`, empty by default).

Operators create a signing key and publish a signature as follows:

```
# Generate a key pair. Keep the private seed secret; commit only the public key.
go run ./tools/signpacks -generate -key-file signing.key
export SPELL_PACK_SIGNING_KEY="$(cat signing.key)"

# Sign a manifest; writes <manifest>.sig (or use -stdout).
go run ./tools/signpacks spellbookdata/packs.json

# Verify locally against a source directory.
SPELL_PACK_PUBLIC_KEY=<public key> spell add gh --source ./packs-source
```

The release workflow and `scripts/publish-packs.sh` sign `packs.json` with
`tools/signpacks` and upload `packs.json.sig` when the
`SPELL_PACK_SIGNING_KEY` secret is set, and skip signing with a note otherwise.
Never commit a private key.

Lookup stays offline. If you address a tool that is not installed, for example
`spell gh pr create`, Spell exits with status 1 and prints the `spell add gh`
command instead of searching or downloading anything.

## Cast policy

1. The goal is matched against the spellbook with the deterministic search
   engine (no LLM).
2. Up to 30 retrieved entries (bounded by a 64000 byte context budget) are
   serialized as grounded context. Cast retrieval enables command-path recall
   with intent-lexicon matching so natural phrasing such as "create a ec2
   instance" reaches run-instances, and "attach a elastic ip" reaches both
   allocate-address and associate-address, even when large AWS help text would
   otherwise push those entries below the BM25 candidate cutoff. The model
   may only choose tools, commands, and flags that appear there; global flags
   are listed on service entries and inherited by completion. Entries with
   many flags show a bounded prefix plus goal-relevant flags from the omitted
   tail, so options such as publish-style port flags are not hidden by flag
   order.
3. Every proposed argv is validated against the spellbook: the tool must
   resolve by name or alias, the command path must exist, every flag must be
   declared for that command, and the entry must be among the retrieved set.
   Unknown flags, unknown commands, or unretrieved entries are rejected as a
   whole; nothing partially valid is displayed.
4. Proposals with `<placeholders>` are shown but refuse to run until values
   are filled in.
5. `-r` runs each step through the runner: exact command plus explanation,
   then confirmation. Destructive steps (marked by spellbook risk hints or
   the runner's own argv checks) require typing `yes`, and `--yes` blocks
   them unless `--allow-destructive` is present.

Provider configuration (defaults point at an OpenAI-compatible endpoint):

| Setting | Default | Override |
| --- | --- | --- |
| mode | `server` unless a direct API key is set | `SPELL_CAST_MODE` or `provider.mode` (`direct` or `server`) |
| base URL | `https://tokenharbor.ai/v1` | `SPELL_LLM_BASE_URL` or `provider.base_url` |
| model | `deepseek-v4.1-flash:free` | `SPELL_LLM_MODEL` or `provider.model` |
| fallback model | none | `SPELL_LLM_FALLBACK_MODEL` or `provider.fallback_model` (direct mode; tried once when the primary fails with a retryable provider error) |
| API key | none | `TOKENHARBOR_API_KEY`, `SPELL_LLM_API_KEY`, or `provider.api_key` |
| timeout | 60s | `SPELL_LLM_TIMEOUT_SECONDS` or `provider.timeout_seconds` |
| cast server URL | `https://spell.nirbhay.me` | `SPELL_CAST_SERVER_URL` or `provider.server_url` (server mode) |
| cast server token | none | `SPELL_CAST_TOKEN` or `provider.server_token` (server mode) |

The config file lives at `os.UserConfigDir()/spell/config.json`
(`SPELL_CONFIG` overrides the path). Keys are never logged or committed.

### Server-hosted cast

By default `spell cast` uses the hosted cast server at
`https://spell.nirbhay.me` so a fresh install needs no provider API key. In
server mode the CLI sends the goal to `POST /api/cast`; the server retrieves
matching spellbook entries with its installed packs, calls the provider with
the server-held key, validates every proposal against its spellbook, and
returns the validated result. Anonymous requests are rate limited per IP and
covered by the server-wide daily web cast cap. Set `SPELL_CAST_TOKEN` or
`provider.server_token` to send a spellweb bearer token for per-token quotas
and audit attribution. Set `SPELL_CAST_SERVER_URL` or `provider.server_url` to
use another server.

When `SPELL_CAST_MODE` and `provider.mode` are unset, configuring an API key
(`TOKENHARBOR_API_KEY`, `SPELL_LLM_API_KEY`, or `provider.api_key`) selects
direct mode automatically. Force either backend with `SPELL_CAST_MODE=direct`
or `SPELL_CAST_MODE=server`. The companion repository
[spellweb](https://github.com/spell-cli/spellweb) implements the server API,
provider proxy, quotas, and audit logging.

```
export SPELL_CAST_SERVER_URL=https://spell.nirbhay.me
export SPELL_CAST_TOKEN="$SPELLWEB_TOKEN"   # optional, per-token quota
spell cast "undo last commit"
```

Direct mode with your own provider key:

```
export SPELL_CAST_MODE=direct
export TOKENHARBOR_API_KEY=...
spell cast "undo last commit"
```

In direct mode, setting `SPELL_LLM_FALLBACK_MODEL` (or
`provider.fallback_model`) retries once with that model when the primary fails
with a retryable provider error: HTTP 429, other non-2xx statuses except 401
and 403, timeouts, transport or read errors, oversized or invalid responses,
no choices, or empty content. Credential rejections are never retried, and a
fallback equal to the primary model is skipped. The reported `model` is the
model that actually answered. Hosted cast applies the same fallback on the
server side.

## Spellbook generation

`tools/spellgen` builds one gzip SQLite pack per tool from committed fixtures,
plus the manifest and the embedded bootstrap copies:

```
go run ./tools/spellgen                  # rebuild spellbookdata/packs/*.db.gz, packs.json, bootstrap/
go run ./tools/spellgen -check           # verify committed packs match fixtures and manifest
go run ./tools/spellgen -refresh -only git,gh    # recapture fixtures from local binaries, then build
go run ./tools/spellgen -bootstrap git,curl      # choose which packs are embedded (default git,curl)
go run ./tools/spellgen -only awscli -json       # machine-readable summary
```

Generator flags: `-check`, `-refresh`, `-only`, `-skip`, `-bootstrap`, `-json`,
`-quiet`, `-root`.

It writes:

- `spellbookdata/packs/<tool>.db.gz`: one pack per registered adapter.
- `spellbookdata/packs.json`: manifest with `schema_version`,
  `generator_version`, the `bootstrap` tool list, and one entry per pack
  (`tool`, `name`, `version`, `entries`, `file`, `size`, `sha256`, `digest`,
  `bootstrap`).
- `spellbookdata/bootstrap/<tool>.db.gz`: copies of the bootstrap packs that
  `spellbookdata` embeds in the binary.

`-check` fails if the manifest digest does not match the fixtures, a pack file
is missing or its SHA-256 differs from the manifest, a pack does not open with
the current schema version or logical digest, a pack does not contain exactly
its advertised tool, or a bootstrap copy differs from its pack. CI runs
`go run ./tools/spellgen -check`, and the release workflow uploads
`spellbookdata/packs/*.db.gz` and `spellbookdata/packs.json` as release assets
alongside the cross-platform binaries so `spell add` can install them.
`scripts/publish-packs.sh` does the same upload manually for an existing or new
release.

Generation is deterministic: the same fixtures always produce the same logical
digest. `--refresh` is the only generator code path that runs external
binaries, and it is never used at runtime.

## Indexed tools

Adapter coverage across the 20 available packs in `spellbookdata/packs/`
(bootstrap packs are embedded in the binary and marked below):

| Tool | Source | Scope |
| --- | --- | --- |
| apt | apt 2.8.4 (amd64) help | root plus 27 package manager commands including update, install, remove, purge, and search |
| git (bootstrap) | local `git help -a` + per-command `-h` | root plus 164 porcelain and common plumbing commands |
| aws | botocore 1.44.18 service models | all 455 service groups; operations expanded for 55 commonly used services |
| cloudflare | local CLI help tree (1.0.0-rc.7) | 800 commands across top-level and nested paths |
| render | local CLI help tree (2.44.0) | full command tree, 137 commands |
| gh | local CLI help tree (2.106.0) | full command tree, 244 commands |
| docker | local CLI help tree (29.10.2) | full tree including compose and buildx, 508 commands |
| kubectl | local CLI help tree (v1.36.1) | full command tree, 109 commands |
| curl (bootstrap) | `curl --help all` (8.23.0) | root command with all 273 flags |
| terraform | pinned binary help (1.17.3) | commands plus state and workspace subcommands, single-dash flags |
| vercel | captured CLI help (69.7.0) | full command tree, 741 commands |
| netlify | captured CLI help (27.33.0) | command tree, 72 commands |
| flyctl | pinned binary help (0.5.39) | command tree, 289 commands |
| railway | captured CLI help (5.91.2) | command tree, 334 commands |
| supabase | captured CLI help (3.7.0) | command tree, 174 commands |
| helm | pinned binary help (4.3.3) | root and two levels, 59 commands |
| gcloud | reference docs snapshot (docs-2026-12-22) | root, 23 major groups, 177 pinned deep commands, 893 entries |
| az | local azure-cli 2.94.1 help | top-level groups and major commands, 1,496 entries |
| stripe | pinned binary help (1.57.0) | control and resource commands, 119 entries |
| rclone | pinned binary help (1.76.1) | root with full global flag reference plus 55 commands |

The 20 packs hold 12,025 entries across 20 tools (about 13.8 MB gzipped in
total). Only the bootstrap packs are embedded in the binary (git about 293 KB
and curl about 45 KB gzipped); larger packs are installed on demand with
`spell add`. Two adapters intentionally curate coverage: aws expands operations
only for the `indexedServices` list in `indexers/awscli/adapter.go` (every
service still has a group entry carrying its full global option set), and
gcloud pins its captured reference pages in `indexers/gcloud/pages.go`. The
full AWS operation data is already in the committed fixture, so widening either
list only requires running `spellgen` and publishing the regenerated packs.

## Adding a tool

Adding a tool requires only a new adapter package, fixtures, and one registry
line. See [docs/adding-a-tool.md](adding-a-tool.md) for the adapter
contract, entry conventions, fixture layout, and test expectations.

## Repository layout

| Path | Purpose |
| --- | --- |
| `cmd/spell` | CLI entrypoint |
| `internal/spellbook` | schema, validation, SQLite store, `Catalog`/`Library` over per-tool packs (`library.go`), pack install and verification (`packs.go`) |
| `internal/search` | FTS5 plus rescoring search engine over all installed packs |
| `internal/complete` | token-aware completion engine |
| `internal/tui` | Bubble Tea inline ghost-text REPL with a suggestion dropdown |
| `internal/agent` | grounded cast agent, direct provider client, and server cast client (`server.go`) |
| `internal/runner` | command display, confirmation, destructive guard, execution |
| `internal/config` | provider and runtime configuration |
| `internal/helptext` | shared help capture and sanitization helpers |
| `internal/generate` | per-tool pack, manifest, and bootstrap builder |
| `indexers/<tool>` | per-tool adapter, fixtures, tests |
| `tools/spellgen` | per-tool pack generator and verifier |
| `tools/signpacks` | Ed25519 manifest signer and signing key generator |
| `spellbookdata/packs` | generated gzip SQLite tool packs, one per adapter |
| `spellbookdata/packs.json` | generated manifest of available packs and bootstrap list |
| `spellbookdata/bootstrap` | copies of the bootstrap packs embedded in the binary |
| `powershell/SpellPredictor` | C# PSReadLine predictor module (`SpellPredictor.dll` and `SpellPredictor.psd1`) built into release assets |
| `scripts/publish-packs.sh` | manually publish packs and manifest to a GitHub release |

## Engineering rules

See [AGENTS.md](../AGENTS.md): no emojis or em dashes anywhere, production-level
error handling, documented exports, deterministic data, and a commit after
every substantial unit of work.
