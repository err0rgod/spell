# Spell engineering rules

These rules apply to every change in this repository.

1. No emojis and no em dashes anywhere: code, comments, documentation, CLI output, web UI, commit messages, and replies. Use plain ASCII punctuation.
2. Write production-level code. Handle errors, validate input, use context timeouts on network calls, avoid panics on user input, and keep paths cross-platform.
3. Document exported identifiers, packages, and non-obvious behavior. Keep README and docs current.
4. Commit after every substantial unit of work with a clear, descriptive message. Never commit secrets or API keys.
5. Distribute independent work across subagents with non-overlapping file ownership, then integrate, review, run `go test ./...`, and commit.

## Architecture invariants

- The spellbook is the single source of truth. Every command, flag, and example shown to a user or an agent must come from the generated SQLite spellbook.
- Lookup is deterministic and offline. Search, lookup, autocomplete, and the web app never call an LLM or the network.
- Cast is the only code path that makes network calls, and only when explicitly invoked.
- The cast agent may only recommend commands and flags present in retrieved spellbook entries. Every proposal is validated against the spellbook before display or execution.
- Commands are executed directly as argv, never through a shell, and only after confirmation unless `--yes` is used for a non-destructive command.
- Adding a tool requires only a new adapter package, fixtures, and one registry entry. Shared schema, search, completion, web, agent, and runner code stay tool-agnostic.

## Layout

- `cmd/spell`: CLI entrypoint.
- `internal/spellbook`: schema, validation, SQLite store, embedded runtime.
- `internal/search`: deterministic FTS5 plus rescoring search engine.
- `internal/complete`: token-aware completion engine.
- `internal/tui`: Bubble Tea inline ghost-text REPL.
- `internal/agent`: grounded cast agent and provider client.
- `internal/runner`: command display, confirmation, destructive guard, execution.
- `internal/web`: embedded web app.
- `internal/config`: provider and runtime configuration.
- `indexers/<tool>`: per-tool adapter, fixtures, tests.
- `tools/spellgen`: snapshot generator and verifier.
