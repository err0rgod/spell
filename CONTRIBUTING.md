# Contributing to Spell

Thanks for helping improve Spell. Contributions of bug fixes, new tool
adapters, documentation, tests, and shell integration improvements are
welcome. By participating, you agree to follow the
[Code of Conduct](CODE_OF_CONDUCT.md). For support channels, see
[SUPPORT.md](SUPPORT.md).

## Ground rules

- The spellbook is the single source of truth. Commands, flags, and examples
  shown to users or agents must come from generated spellbook packs.
- Search, lookup, autocomplete, and the web app stay deterministic and
  offline. Only `spell cast` may call an LLM, and only when invoked.
- Commands execute directly as argv, never through a shell.
- Keep the repository ASCII-only: no emojis and no em dashes in code, comments,
  documentation, CLI output, or commits.
- Never commit API keys, tokens, or local `.env` files.

## Development setup

Requirements: Go 1.26 or newer for the CLI. The spellbook packs use a pure Go
SQLite driver, so `CGO_ENABLED=0` builds are supported.

```sh
git clone https://github.com/spell-cli/spell.git
cd spell
go build ./...
go test ./...
go run ./tools/spellgen -check
```

To try your build without installing over an existing copy:

```sh
go build -o ./spell-dev ./cmd/spell
./spell-dev --version
```

## Adding or updating a tool pack

Tool adapters live in `indexers/<tool>`. A new tool usually needs only:

1. A new adapter package with its help fixtures and tests.
2. One registration entry in the indexer registry.
3. Regenerated packs with `go run ./tools/spellgen`.

Shared completion, search, agent, runner, and TUI code must stay tool
agnostic. See `docs/adding-a-tool.md` and `docs/architecture.md` for details.

## Before opening a pull request

- Format Go code with `gofmt -w` on changed files.
- Run `go test ./...` and `go vet ./...`.
- Run `go run ./tools/spellgen -check` if you touched fixtures, adapters, or
  generated pack data.
- Update `README.md` or `docs/` when behavior or commands change.
- Keep commits focused with clear messages. Pull requests should explain the
  problem, the fix, and how it was verified.
- For security issues, follow `SECURITY.md` instead of opening a public issue.

## Shell integration checks

Completion and predictor changes should be exercised in real shells when
possible:

- bash and zsh on Linux or macOS (`spell completion bash`, `spell completion zsh`)
- PowerShell 7.2+ with PSReadLine 2.2.2+ and `SpellPredictor`
- Windows PowerShell 5.1 with the `Register-ArgumentCompleter` script

Mention which shells and platforms you tested in the pull request.

## Discussing ideas

Use GitHub Discussions for questions, tool requests, and design proposals.
Use issues for reproducible bugs and concrete feature requests.
