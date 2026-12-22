# Spell

Spell is a command companion for terminal tools. One programmatically generated
SQLite spellbook powers deterministic offline search, token-aware autocomplete,
an embedded web app, and an optional grounded "cast" agent that can run
validated commands.

```
spell "undo last commit"          deterministic search across every indexed tool
spell git commit --amend          command anatomy for the exact command
spell cast "deploy my app"        grounded proposal, validated against the spellbook
spell cast "rollback" -r          proposal + guarded execution with confirmation
spell web                         embedded web app on 127.0.0.1:7777
spell                             interactive mode with inline ghost-text completion
```

## Why Spell

- **One source of truth.** Every command, flag, and example shown to a user or
  an agent comes from a generated SQLite spellbook, built from real CLI help
  and models by per-tool adapters. Nothing is invented.
- **Lookup is deterministic and offline.** Search, autocomplete, and the web
  app never call an LLM or the network. FTS5 plus deterministic rescoring,
  an intent lexicon, and bounded typo correction produce stable results.
- **Cast is the only network path.** `spell cast "goal"` retrieves spellbook
  entries, asks an OpenAI-compatible model to choose among them, and rejects
  any command that is not grounded in the retrieved entries. Without an API
  key everything else keeps working.
- **Execution is guarded.** Commands run as argv, never through a shell, and
  only after display plus confirmation. Destructive commands require typing
  `yes` interactively, and `--yes` never allows a destructive command unless
  `--allow-destructive` is also passed.

## Install and build

Requirements: Go 1.26 or newer.

```
go build ./cmd/spell          # build the spell binary
go test ./...                 # run the full test suite
```

The first run extracts the embedded spellbook to the user cache directory.
`SPELL_SPELLBOOK=/path/to/spellbook.db` overrides the database path for
development.

## Command line

| Invocation | Behavior |
| --- | --- |
| `spell` | interactive TUI with inline ghost-text autocomplete |
| `spell "query"` | deterministic search (use quotes for multiword queries) |
| `spell git commit --amend` | full anatomy for one command |
| `spell cast "goal"` | grounded proposal from the cast agent |
| `spell cast "goal" -r` | display, confirm, then run proposed commands |
| `spell web --addr :7777` | embedded web app |

Flags are parsed anywhere on the line:

- `-a`, `--cast`: alias for cast.
- `-r`, `--run`: run proposed commands after display and confirmation.
- `--yes`: assume yes for non-destructive commands.
- `--allow-destructive`: additionally permit destructive commands under `--yes`.
- `-t/--tool ID`, `-n/--limit N`, `--json`: search controls.
- `--addr ADDR`: listen address for the web app.

## Cast policy

1. The goal is matched against the spellbook with the deterministic search
   engine (no LLM).
2. Up to 20 retrieved entries are serialized as grounded context. The model
   may only choose tools, commands, and flags that appear there; global flags
   are listed on service entries and inherited by completion.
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
| base URL | `https://tokenharbor.ai/v1` | `SPELL_LLM_BASE_URL` or `provider.base_url` |
| model | `deepseek-v4.1-flash-1214` | `SPELL_LLM_MODEL` or `provider.model` |
| API key | none | `TOKENHARBOR_API_KEY`, `SPELL_LLM_API_KEY`, or `provider.api_key` |
| timeout | 60s | `SPELL_LLM_TIMEOUT_SECONDS` or `provider.timeout_seconds` |

The config file lives at `os.UserConfigDir()/spell/config.json`
(`SPELL_CONFIG` overrides the path). Keys are never logged or committed.

## Spellbook generation

The snapshot is generated from committed fixtures:

```
go run ./tools/spellgen                  # rebuild spellbookdata/spellbook.db.gz
go run ./tools/spellgen -check           # verify the committed snapshot is current
go run ./tools/spellgen -refresh -only git,gh    # recapture fixtures from local binaries
go run ./tools/spellgen -only awscli -json       # machine-readable summary
```

Generation is deterministic: the same fixtures always produce the same
logical digest, and `spell` warns if the embedded snapshot is older than the
fixtures. `--refresh` is the only code path that runs external binaries, and
it is never used at runtime.

## Indexed tools

Adapter coverage as shipped in `spellbookdata/spellbook.db.gz`:

| Tool | Source | Scope |
| --- | --- | --- |
| git | local `git help -a` + per-command `-h` | root plus 164 porcelain and common plumbing commands |
| aws | botocore 1.44.18 service models | all 455 service groups; operations expanded for 55 commonly used services |
| cloudflare | local CLI help tree (1.0.0-rc.7) | 800 commands across top-level and nested paths |
| render | local CLI help tree (2.44.0) | full command tree, 137 commands |
| gh | local CLI help tree (2.106.0) | full command tree, 244 commands |
| docker | local CLI help tree (29.10.2) | full tree including compose and buildx, 508 commands |
| kubectl | local CLI help tree (v1.36.1) | full command tree, 109 commands |
| curl | `curl --help all` (8.23.0) | root command with all 273 flags |
| terraform | pinned binary help (1.17.3) | commands plus state and workspace subcommands, single-dash flags |
| vercel | captured CLI help (69.7.0) | full command tree, 741 commands |
| netlify | captured CLI help (27.33.0) | command tree, 72 commands |
| flyctl | pinned binary help (0.5.39) | command tree, 289 commands |
| railway | captured CLI help (5.91.2) | command tree, 334 commands |
| supabase | captured CLI help (3.7.0) | command tree, 174 commands |
| helm | pinned binary help (4.3.3) | root and two levels, 59 commands |
| gcloud | reference docs snapshot (docs-2026-12-22) | root, 23 major groups, 170 pinned deep commands, 862 entries |
| az | local azure-cli 2.94.1 help | top-level groups and major commands, 1,496 entries |
| stripe | pinned binary help (1.57.0) | control and resource commands, 119 entries |
| rclone | pinned binary help (1.76.1) | root with full global flag reference plus 55 commands |

The embedded snapshot holds 11,966 entries across 19 tools (about 12.9 MB
gzipped). Two adapters intentionally curate coverage to keep the binary small:
aws expands operations only for the `indexedServices` list in
`indexers/awscli/adapter.go` (every service still has a group entry carrying
its full global option set), and gcloud pins its captured reference pages in
`indexers/gcloud/pages.go`. The full AWS operation data is already in the
committed fixture, so widening either list only requires a regenerated
snapshot.

## Adding a tool

Adding a tool requires only a new adapter package, fixtures, and one registry
line. See [docs/adding-a-tool.md](docs/adding-a-tool.md) for the adapter
contract, entry conventions, fixture layout, and test expectations.

## Web app

`spell web` serves the same spellbook at `http://127.0.0.1:7777`:

- `/` search with token-aware autocomplete (`/api/search`, `/api/complete`)
- `/tools` and `/tools/{tool}` browse tools with grouping, filtering, and
  pagination for large tools such as aws
- `/command/{id}` full command anatomy with flags, args, examples, and risks
- no cast endpoint: the web app is read-only and offline

## Repository layout

| Path | Purpose |
| --- | --- |
| `cmd/spell` | CLI entrypoint |
| `internal/spellbook` | schema, validation, SQLite store, embedded runtime |
| `internal/search` | FTS5 plus rescoring search engine |
| `internal/complete` | token-aware completion engine |
| `internal/tui` | Bubble Tea inline ghost-text REPL |
| `internal/agent` | grounded cast agent and provider client |
| `internal/runner` | command display, confirmation, destructive guard, execution |
| `internal/web` | embedded web app |
| `internal/config` | provider and runtime configuration |
| `internal/helptext` | shared help capture and sanitization helpers |
| `indexers/<tool>` | per-tool adapter, fixtures, tests |
| `tools/spellgen` | snapshot generator and verifier |

## Engineering rules

See [AGENTS.md](AGENTS.md): no emojis or em dashes anywhere, production-level
error handling, documented exports, deterministic data, and a commit after
every substantial unit of work.
