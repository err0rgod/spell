# Spell

[![CI](https://github.com/err0rgod/spell/actions/workflows/ci.yml/badge.svg?branch=master)](https://github.com/err0rgod/spell/actions/workflows/ci.yml)
[![Release](https://github.com/err0rgod/spell/actions/workflows/release.yml/badge.svg)](https://github.com/err0rgod/spell/actions/workflows/release.yml)
[![Latest release](https://img.shields.io/github/v/release/err0rgod/spell)](https://github.com/err0rgod/spell/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Hosted](https://img.shields.io/badge/hosted-spell.nirbhay.me-black)](https://spell.nirbhay.me)

**Ask for a command. Get a grounded one.**

Spell is an offline-first command companion for terminal tools. Ask for what
you want in plain language and Spell finds the matching command, checks every
flag against its generated SQLite spellbook, and can run the validated steps
after you confirm. No shell guessing, no invented flags.

- **Web app and hosted cast:** [spell.nirbhay.me](https://spell.nirbhay.me)
- **Companion server:** [err0rgod/spellweb](https://github.com/err0rgod/spellweb)
- **License:** MIT. Use it, fork it, contribute.

## Install

Linux and macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/err0rgod/spell/master/scripts/install.sh | sh
```

Windows PowerShell:

```powershell
irm https://raw.githubusercontent.com/err0rgod/spell/master/scripts/install.ps1 | iex
```

The one-line installers verify checksums, install the binary, add it to PATH,
set up shell completion for your detected shells, and install the PowerShell 7
predictive suggestions module when available. Restart your shell or open a new
terminal, then run `spell --version`.

## Demo

Real recordings across Cloudflare, GitHub CLI, AWS CLI, Terraform, PowerShell,
and zsh.

`spell cast "create a github issue and open a pull request"` turns a complex
multi-step goal into validated GitHub CLI commands from the hosted server. No
local API key is needed.

<p align="center">
  <img src="docs/assets/demo-cast.gif" width="760" alt="Terminal demo: spell cast create a github issue and open a pull request returns gh issue create and gh pr create">
</p>

`spell "purge cloudflare cache" -n 5` is deterministic, offline search across
every installed tool, including deep Cloudflare command trees.

<p align="center">
  <img src="docs/assets/demo-search.gif" width="760" alt="Terminal demo: spell purge cloudflare cache lists ranked Cloudflare cache purge, purge-environment, and invalidate commands">
</p>

PowerShell 7 predictive IntelliSense completes complex GitHub CLI commands
live: typing `spell gh pr cr` suggests `spell gh pr create`, Tab accepts it,
then typing `--draft` and Esc leaves the complete `spell gh pr create --draft`
command ready to run.

<p align="center">
  <img src="docs/assets/demo-completion.gif" width="760" alt="PowerShell demo: typing spell gh pr cr suggests spell gh pr create, Tab accepts it, and the line completes to spell gh pr create --draft">
</p>

Zsh with zsh-autocomplete shows live full command lines as you type. Here
`spell terraform pl` suggests `spell terraform plan`; pressing Tab inserts the
complete command. `install.sh` sets this up automatically when `git` is
available.

<p align="center">
  <img src="docs/assets/demo-zsh.gif" width="760" alt="Zsh demo: typing spell terraform pl suggests spell terraform plan and Tab completes the command line">
</p>

### Video with typing sound

A short polished recording of `spell cast "create a ec2 instance and attach a
elastic ip"` with mechanical-key typing sound and three validated AWS CLI
steps:

[![Play the AWS EC2 cast terminal demo video with typing sound](docs/assets/demo-cast-poster.png)](https://spell.nirbhay.me/demo-cast.mp4)

[Watch the 12-second MP4 demo with sound](https://spell.nirbhay.me/demo-cast.mp4).
It is 1280x720 H.264 with AAC audio and plays inline in a browser. The file is
also committed at [docs/assets/demo-cast.mp4](docs/assets/demo-cast.mp4).

## Try it

```sh
spell "undo last commit"                  # offline deterministic search
spell git commit --amend                  # command anatomy, flags, examples
spell cast "create an ec2 instance and attach an elastic ip"  # grounded plan
spell cast "rollback the deploy" -r       # show, confirm, then run safely
spell                                     # interactive TUI with live suggestions
```

- `spell cast` defaults to the hosted server at `https://spell.nirbhay.me`,
  so no API key is needed. Set `TOKENHARBOR_API_KEY` or `SPELL_LLM_API_KEY` to
  use direct mode with your own provider key, or force a mode with
  `SPELL_CAST_MODE=direct` or `SPELL_CAST_MODE=server`.
- `spell quiet on` limits live shell suggestions to lines that start with
  `spell`. Run `spell quiet off` to restore suggestions everywhere.
- Commands execute as argv, never through a shell. Destructive commands require
  typed confirmation; `--yes` never bypasses the destructive guard without
  `--allow-destructive`.

## What it does

- **One source of truth.** Every command, flag, and example comes from
  generated per-tool SQLite packs built from real CLI help and models by
  per-tool adapters. Nothing is invented.
- **Offline lookup and autocomplete.** Search, lookup, shell completion, and
  the interactive TUI use deterministic FTS5 plus rescoring. They never call
  an LLM or the network.
- **Grounded cast proposals.** Cast retrieves relevant spellbook entries,
  asks an OpenAI-compatible model to choose among them, and validates every
  proposed tool, command path, and flag before showing it. Proposals with
  `<placeholders>` are shown but blocked from execution until filled in.
- **Guarded execution.** Proposed steps are displayed with explanations before
  running. Commands run directly as argv with confirmation.
- **Fast shell integration.** Bash cycle completion, native zsh completion plus
  optional live zsh-autocomplete suggestions, fish completions, and PowerShell
  7.2+ predictive IntelliSense through the `SpellPredictor` module and a
  persistent completion daemon.

## Tool packs

`spell` embeds a small bootstrap spellbook for `git` and `curl` and installs
larger tool packs on demand with `spell add <tool>`. There are 19 available
packs covering 11,997 entries, including AWS CLI, Azure, gcloud, Cloudflare,
Docker, GitHub CLI, Kubernetes, Terraform, Vercel, Fly.io, Railway, Render,
Supabase, Stripe, rclone, Netlify, Helm, git, and curl.

```sh
spell list
spell add gh docker kubectl terraform
spell update
```

## Shell support

The one-line installers set up shell completion automatically. You can also
print each script yourself:

```sh
eval "$(spell completion bash)"
eval "$(spell completion zsh)"     # add to ~/.zshrc after compinit
spell completion fish > ~/.config/fish/completions/spell.fish
spell completion powershell | Out-String | Invoke-Expression
```

- **zsh:** `install.sh` installs [zsh-autocomplete](https://github.com/marlonrichert/zsh-autocomplete)
  when `git` is available, so full command lines appear live as you type with a
  bright cyan typed prefix. `spell quiet on` restricts live suggestions to
  `spell` lines.
- **PowerShell:** Windows PowerShell 5.1 keeps tab completion. PowerShell 7.2+
  with PSReadLine 2.2.2+ gets live dropdown suggestions from the bundled
  `SpellPredictor` module. On a `spell` line, Tab accepts the top suggestion
  instead of falling back to filesystem completion. F2 switches between the
  dropdown list and inline ghost text.
- **bash and fish:** Tab completion works offline through
  `spell complete --line L --cursor N --plain`; bash cycles completions with
  Tab and Shift-Tab.

Full completion details, environment variables, and predictor behavior are in
the [reference manual](docs/reference.md#shell-completion).

## Platforms

| OS | Architectures | Archive |
| --- | --- | --- |
| Linux | amd64, arm64 | `spell_<tag>_linux_<arch>.tar.gz` |
| macOS | amd64 (Intel), arm64 (Apple Silicon) | `spell_<tag>_darwin_<arch>.tar.gz` |
| Windows | amd64, arm64 | `spell_<tag>_windows_<arch>.zip` |

macOS binaries are built, unit-tested, and smoke-tested in CI on GitHub macOS
runners, and `install.sh` is POSIX shell. Interactive live-suggestion sessions
for zsh-autocomplete and the PowerShell predictor have been verified on Linux
and Windows; a physical macOS interactive terminal recording has not been
recorded yet. If you hit a macOS shell issue, please open an issue with your
shell and terminal details.

## Build from source

Requirements: Go 1.26 or newer. The SQLite driver is pure Go, so
`CGO_ENABLED=0` builds work everywhere.

```sh
git clone https://github.com/err0rgod/spell.git
cd spell
go build ./cmd/spell
go test ./...
go run ./tools/spellgen -check
```

## Documentation

| Document | What is inside |
| --- | --- |
| [docs/reference.md](docs/reference.md) | Full CLI reference, JSON output shapes, shell completion internals, tool packs and signing, cast policy, hosted cast configuration, spellbook generation, indexed tools, repository layout |
| [docs/architecture.md](docs/architecture.md) | Package architecture and design decisions |
| [docs/adding-a-tool.md](docs/adding-a-tool.md) | Adapter contract and how to add tool packs |
| [CONTRIBUTING.md](CONTRIBUTING.md) | Development setup, tests, and pull request checklist |
| [SECURITY.md](SECURITY.md) | Private vulnerability reporting and security scope |
| [AGENTS.md](AGENTS.md) | Engineering rules used by contributors and agents |

## Community

- Questions, ideas, and tool proposals: [GitHub Discussions](https://github.com/err0rgod/spell/discussions)
- Bugs and feature requests: [issues](https://github.com/err0rgod/spell/issues) (templates are provided)
- Security reports: [private security advisory](https://github.com/err0rgod/spell/security/advisories/new), never a public issue

If Spell saves you a lookup, [star the repository](https://github.com/err0rgod/spell)
and tell your team. Contributions are welcome.

## License

MIT. See [LICENSE](LICENSE).
