# ADR 002: Isolated login and runtime reload

## Status

Accepted

## Context

Switching accounts should change only the credential, not the user's working environment. `~/.gemini/antigravity-cli` holds shared conversations, brain artifacts, settings, and project trust, while `credential-user-scope` and the token are account-bound. Running sessions (agy server, Paseo agents) cache the token in memory and must be reloaded to pick up a new account without losing conversation context.

## Decision

1. Add `agy-slot login NAME`: run official `agy login` in a temporary HOME with `AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1`, then store only the token and scope snapshot. Never touch the live slot or shared `.gemini` state. Remove the temporary HOME on every exit path.
2. Add a runtime reload adapter invoked after a successful switch (`reload_runtime` setting, default true):
   - `agy server`: query `agy server status`; restart with `agy server restart --force` only when status explicitly reports zero active turns; skip on unknown status or active turns.
   - Paseo: query `paseo ls --json`; reload only `provider=antigravity` agents with `status=idle`; skip running agents.
   - Failures are warnings, never rollback of an already-committed switch.
3. Keep conversation and project state shared across accounts; do not create per-account `.gemini` copies.

## Consequences

- Adding an account no longer requires logging out of the live account.
- Running sessions can pick up the new account without losing conversations, but active turns are never interrupted.
- A running Paseo agent may remain on the old account until it becomes idle and is reloaded.
- Isolated login requires a working official `agy login` flow; on headless hosts use `--no-browser`.
