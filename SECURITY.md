# Security Policy

## Reporting a vulnerability

Please report security vulnerabilities privately through GitHub Security
Advisories on this repository:

https://github.com/spell-cli/spell/security/advisories/new

Do not open a public issue for a vulnerability, and do not include API keys,
tokens, or other secrets in an advisory, issue, comment, or commit. If a
secret was exposed, revoke or rotate it first.

Please include:

- A description of the issue and its impact.
- Steps to reproduce or a minimal proof of concept.
- Affected version, operating system, and shell if relevant.
- Any suggested fix or mitigation.

## Scope

Spell is a local CLI. Security-relevant areas include:

- Command execution in the runner and cast `--run` path, including
  confirmation, destructive command guards, and argument handling.
- Validation of model proposals against the spellbook.
- Provider and cast server credential handling, error messages, and logs.
- Hosted cast proxy behavior and the companion repository
  [spellweb](https://github.com/spell-cli/spellweb).

## Supported versions

Security fixes are made on the latest released version. Older releases may
not receive patches; upgrade to the latest release before reporting an issue
if possible.

## Safe defaults

- Cast requires an explicit invocation and sends only the goal and grounded
  context to the configured cast backend.
- Commands run as argv, never through a shell.
- Destructive proposals require typed confirmation; `--yes` does not bypass
  the destructive guard unless `--allow-destructive` is also present.
- API keys belong in the local config file or environment, never in the
  repository or command examples. Prefer the hosted cast default over copying
  provider keys to machines that do not need them.
