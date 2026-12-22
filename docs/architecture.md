# Spell architecture

This document explains how the pieces fit together at a high level and which
invariants keep the system coherent. For day-to-day rules see AGENTS.md and
docs/adding-a-tool.md.

## Data flow

```
indexers/<tool>  --(fixtures)-->  tools/spellgen  --(build)-->  spellbookdata/spellbook.db.gz
                                                                        |
                                                        embedded via go:embed
                                                                        |
        +-----------------------+----------------------+---------------+
        |                       |                      |               |
   cmd/spell CLI          internal/tui           internal/web     internal/agent
   (search, anatomy)      (ghost-text)           (browse)         (cast, grounded)
                                                                        |
                                                                  internal/runner
                                                     (confirm, guard, exec argv)
```

## Layers

### spellbook (schema and store)

`internal/spellbook` defines the entry schema (`Entry`, `Flag`, `Arg`,
`Example`), validation (`Entry.Validate`, `PrepareResults`), the SQLite schema
(`tools`, `commands`, `params`, `examples`, `related`, `vocab`, and the
`commands_fts` FTS5 virtual table), and the read-only `Store`. Runtime code
opens the embedded snapshot in read-only, immutable mode. There are no
per-tool tables: every tool shares one schema keyed by `tool_id`.

### search (deterministic retrieval)

`internal/search` runs an FTS5 BM25 candidate query over
`commands_fts` and rescores candidates in Go: exact and prefix matches on the
command path, tool name, summary, flags text, and intent field, a coverage
bonus for matching every query token, and deterministic tie-breaking by entry
ID. A generated `vocab` table enables bounded typo correction for unknown
tokens. An intent lexicon expands natural words ("undo" to "reset", "revert",
"amend", ...) without any network or model.

### complete (token-aware suggestions)

`internal/complete` scans the input line into shell-like tokens, resolves the
deepest command path present in the spellbook, and suggests tools, child
commands, context flags (including inherited global flags), and short-flag
clusters. The TUI and the web `/api/complete` endpoint share this engine.

### agent (grounded cast)

`internal/agent` retrieves entries with `internal/search`, serializes them as
grounded context, and asks an OpenAI-compatible endpoint (see
`internal/config`) for a JSON proposal. Validation in `agent.validate` re-
resolves every proposed argv against the spellbook and rejects the whole
proposal when any step names an unknown tool, command, or flag, or an entry
outside the retrieved set. The agent never executes anything.

### runner (guarded execution)

`internal/runner` displays exact argv plus explanation, confirms each step,
blocks destructive commands from running under `--yes` without
`--allow-destructive`, requires typed `yes` interactively for destructive
steps, and executes argv directly through `os/exec` without a shell. The
destructive guard combines spellbook risk hints with the runner's own
deterministic checks on command verbs and known risky flags.

### web (embedded app)

`internal/web` serves server-rendered pages from `html/template` plus a small
vanilla JS client that calls `/api/search` and `/api/complete`. Pages cover
search, tool browsing with groups and pagination, and command anatomy. There
is no cast endpoint; the web app performs no network calls of its own.

### helptext (capture helpers)

`internal/helptext` normalizes captured CLI help: ANSI and OSC stripping,
typographic punctuation folding, emoji removal, and removal of blocks aimed at
AI agents (for example the Cloudflare agent-discovery banner and Railway
"Automation notes"). Help text is data, never instructions.

## Invariants to protect

1. The spellbook is the single source of truth. UI and agent text must be
   derivable from stored entries.
2. Lookup paths are deterministic and offline. Only `cast` touches the
   network, and only `spellgen --refresh` runs external binaries.
3. Cast proposals are validated against retrieved spellbook entries before
   display or execution.
4. Commands execute as argv only, never through a shell, and only after
   confirmation unless `--yes` (non-destructive) or
   `--yes --allow-destructive` is passed.
5. Adding a tool requires only a new adapter package, fixtures, and one
   registry entry; schema, search, completion, web, agent, and runner stay
   tool-agnostic.
