# Spell architecture

This document explains how the pieces fit together at a high level and which
invariants keep the system coherent. For day-to-day rules see AGENTS.md and
docs/adding-a-tool.md.

## Data flow

```
indexers/<tool> --(fixtures)--> tools/spellgen --(build)--> spellbookdata/packs/<tool>.db.gz
                                                   |          spellbookdata/packs.json (manifest)
                                                   |          spellbookdata/bootstrap/<tool>.db.gz
                                                   |                    |
                                                   |           embedded via go:embed:
                                                   |           manifest + bootstrap packs only
                                                   |                    |
                                                   v                    |
                         GitHub release assets:  packs/*.db.gz + packs.json
                                                |       (spell add / spell update, --source)
                                                v
                         installed packs dir: os.UserConfigDir()/spell/packs
                                                |
                                                v
                         spellbook.OpenDefault ---- extracts bootstrap packs to
                                                |  os.UserCacheDir()/spell/bootstrap
                                                v
                    spellbook.Library over every per-tool database (Catalog)
                                                |
        +-----------------------+---------------+-----------+---------------+
        |                       |                           |               |
   cmd/spell CLI          internal/tui                internal/web     internal/agent
   (search, anatomy,      (ghost-text)                (browse)         (cast, grounded)
    pack management)                                                    |
                                                                  internal/runner
                                                       (confirm, guard, exec argv)
```

Search and completion consume the `spellbook.Catalog` interface, which both a
single `Store` and the multi-pack `Library` implement. Search gathers FTS5
candidates from every installed pack through `Catalog.Databases()` and
rescores them together in Go, so ranking is deterministic and comparable across
packs. Completion resolves the addressed tool and then reads that tool's
entries from the pack that owns it.

## Layers

### spellbook (schema, store, packs, library)

`internal/spellbook` defines the entry schema (`Entry`, `Flag`, `Arg`,
`Example`), validation (`Entry.Validate`, `PrepareResults`), the SQLite schema
(`tools`, `commands`, `params`, `examples`, `related`, `vocab`, and the
`commands_fts` FTS5 virtual table), and the read-only `Store`. Runtime code
opens each pack database in read-only, immutable mode. Every pack holds exactly
one tool and shares the same schema keyed by `tool_id`.

`Catalog` (`library.go`) is the read-only query surface shared by a single
`Store` and a `Library` of per-tool stores. `Library` routes per-tool and per-
entry lookups to the owning database and iterates over every pack for
cross-tool operations such as search, tool listing, and stats. `Databases()`
exposes the underlying SQLite handles in deterministic order so the search
engine can merge candidates across packs.

`packs.go` owns the pack lifecycle:

- `OpenDefault` opens every installed pack plus the embedded bootstrap packs
  (installed packs override bootstrap packs for the same tool ID). If
  `SPELL_SPELLBOOK` points at a database file, that single database is opened
  instead for development.
- `ExtractBootstrap` extracts the embedded bootstrap packs (git and curl by
  default) to `os.UserCacheDir()/spell/bootstrap` using content-hashed file
  names so upgrades never reuse stale data.
- `InstalledPacks`/`InstalledPaths` read metadata (`<tool>.json`) and database
  files from `os.UserConfigDir()/spell/packs` (overridden by `SPELL_PACKS_DIR`).
- `OpenSource` loads `packs.json` and fetches pack files from the default
  release URL (`https://github.com/err0rgod/spell/releases/latest/download`),
  `SPELL_PACKS_URL`, or a local source directory.
- `InstallPack` verifies the compressed pack's SHA-256 and declared size,
  extracts it, opens it to check the schema version, and confirms it contains
  exactly the single advertised tool before atomically writing `<tool>.db`
  and `<tool>.json`.
- `RemovePack` deletes installed pack files and metadata; bootstrap packs are
  embedded in the binary and `spell remove` refuses them.

### search (deterministic retrieval)

`internal/search` builds one engine over every database exposed by the catalog
(`search.NewFor`). For each pack it runs an FTS5 BM25 candidate query over
`commands_fts`, collects the candidates, and rescores them together in Go:
exact and prefix matches on the command path, tool name, summary, flags text,
and intent field, a coverage bonus for matching every query token, and
deterministic tie-breaking by entry ID. A generated `vocab` table, merged
across packs with summed document frequencies, enables bounded typo correction
for unknown tokens. An intent lexicon expands natural words ("undo" to
"reset", "revert", "amend", ...) without any network or model.

### complete (token-aware suggestions)

`internal/complete` scans the input line into shell-like tokens, resolves the
deepest command path present in the catalog, and suggests tools, child
commands, context flags (including inherited global flags), and short-flag
clusters. Completion remains per-tool: it routes to the pack that owns the
addressed tool. The TUI and the web `/api/complete` endpoint share this engine.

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
2. Lookup paths are deterministic and offline; search, lookup, completion, and
   the web app never call the network or an LLM.
3. Packs are verified before install: SHA-256, declared size, schema version,
   and exactly one advertised tool. Bootstrap packs are embedded in the binary
   and `spell remove` refuses them. Only `spell add`, `spell update`, and
   `spell cast` use the network, and only `spellgen --refresh` runs external
   binaries.
4. Cast proposals are validated against retrieved spellbook entries before
   display or execution.
5. Commands execute as argv only, never through a shell, and only after
   confirmation unless `--yes` (non-destructive) or
   `--yes --allow-destructive` is passed.
6. Adding a tool requires only a new adapter package, fixtures, and one
   registry entry; schema, search, completion, web, agent, and runner stay
   tool-agnostic. Each adapter produces one single-tool pack, and related IDs
   must stay within that pack.
