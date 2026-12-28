# Architecture

## Goals

1. Keep credentials in the OS keyring whenever possible.
2. Make every switch a verifiable, reversible transaction.
3. Treat automatic rotation as opt-in and policy-sensitive.
4. Use only official `agy` and Antigravity client interfaces.
5. Ship as a single static binary per platform.

## Layers

```text
cli
  -> app (orchestration: accounts, switch, usage, watch, doctor)
       -> core (pure domain, settings, parsing, decisions)
       -> store (metadata, atomic files, lock, audit)
       -> vault (chunked, checksummed snapshots over secret.Store)
       -> secret (keyring or encrypted file store)
       -> token (live slot adapter)
       -> platform (processes, runner, notifier, service manager)
```

The CLI is intentionally thin. Business decisions such as rotation order, low-quota checks, and next-account selection live in `internal/core` or `internal/app` and are tested without real credentials.

## Credential model

The live slot is the exact entry read by Antigravity and `agy`:

- macOS: Keychain generic password, service `gemini`, accounts `antigravity-unified` and `antigravity`
- Linux desktop: Secret Service attributes `service=gemini`, `username=antigravity`
- File backend: `antigravity-oauth-token` or `antigravity-oauth-token-unified`

Each saved account has a snapshot containing:

- raw live token representation
- base64 of the optional `credential-user-scope` file
- captured timestamp, email, token fingerprint

The snapshot JSON is stored in a chunked vault. Chunk values are base64 so all secret-store adapters receive printable strings. Chunks hold 2400 raw bytes (3200 base64 characters) so that one chunk plus its `security -i` command prefix stays under the 4000-byte line cap.

The manifest contains SHA-256, size, chunk count, and a generation id. A write is a small transaction:

```text
write chunks under a new generation  (vault:<id>:g<gen>:chunk:<n>)
  -> read the new generation back and verify size and checksum
  -> replace the manifest             (vault:<id>)  <- commit point
  -> read the manifest back
  -> delete the previous generation's chunks
```

A failure before the commit point removes the partial generation and leaves the previous snapshot readable. Reads verify size and checksum and reject manifests with implausible counts. Manifests without a generation (first 0.1 builds, `vault:<id>:chunk:<n>`) are still readable and are migrated on the next write.

## Switch transaction

```text
acquire exclusive lock
  -> load metadata, account, and snapshot (inside the lock)
  -> check the snapshot's token belongs to the target account
  -> read the live slot                      (read error: abort)
  -> list running processes                  (error: abort)
  -> refuse if desktop app runs without --restart-app
  -> refuse if the current login is unsaved  (unless --discard-current)
  -> read the current scope file             (error: abort)
  -> resave the current token into its snapshot (error: abort)
  -> stop desktop app if --restart-app
  ---- nothing above modifies the live slot ----
  -> write target token to live slot
  -> read back; verify email and full token
  -> apply scope file
  -> save metadata (last switch: target, previous email, old PIDs)
  -> audit
release lock
  -> relaunch app if it was stopped (also after a rollback)
  -> reload idle agy server and Paseo agents (unless --no-reload-runtime)
  -> start bounded guardian if old agy processes remain
```

Any failure after the live-slot write restores the previous slot (and the scope file if it was touched). The restore is read back and retried once. If it still fails, the error and the audit record say `ROLLBACK FAILED` and name the account to switch back to.

`--dry-run` runs the same planning step without the lock and without writing anything.

## Locking

One lock file (`.lock`) guards the live slot, the vault, `accounts.json`, and `config.json`. Unix uses `flock`; Windows uses `LockFileEx`. Both are owned by the open handle, so a crashed process cannot leave a stale lock. Acquisition polls for up to 60 seconds and then fails with a clear error. The lock is not re-entrant; code that holds it never calls back into a locking function.

## Process handling

- Desktop app: optional stop and relaunch only with `--restart-app`.
- Terminal `agy`: never terminated. The user is told to finish and reopen with `agy -c`.
- Shared `agy server`: restarted with `agy server restart --force` only when `agy server status` explicitly reports zero active turns. Unknown output or active turns skip the restart.
- Paseo: `paseo ls --json` finds `provider=antigravity` agents; only `idle` agents are reloaded with `paseo agent reload`. Running agents are left alone.
- Guardian: short-lived detached process for at most `guardian_minutes`. Each tick runs under the lock. It only acts while old agy PIDs are alive and the live slot has reverted to the account that was switched away from; it first stores that token in the previous account's snapshot, then re-applies and verifies the target. It exits on sign-out, on any other identity, when a newer switch is recorded, or when the account is removed.

## Isolated login

`agy-slot login NAME` runs `agy login` in a temporary HOME with `AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1`, captures only the resulting OAuth token and `credential-user-scope`, stores a snapshot, and removes the temporary directory. The live token/keyring and the shared `~/.gemini` conversations, brain, settings, and project state are untouched. This is an onboarding sandbox, not a per-account work profile.

## Quota probing

- Current account: `agy usage`.
- Other accounts: temporary HOME, token file written with 0600, environment `AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1`, then `agy usage`. The temporary directory is removed.
- Parser accepts the documented four-column tab-separated output with a 0–100 percentage. A non-zero exit status, a timeout, or no parsable rows is an error and never leads to a switch. The "login expired" heuristic is consulted only when no rows parsed.
- Probe directories left by a killed run are removed on the next probe.

## Automatic switching

Every automatic switch, whether triggered by low quota or an expired login, passes one gate in order: no active hold on the current account, `auto_switch` enabled, an eligible target (not expired, not marked low), and fewer than `max_switches_per_hour` switches in the last hour. The count is the larger of the audit log's successful switches and the attempts recorded in `watch_state.json`; the attempt is recorded before the switch and the switch is skipped if it cannot be recorded. `watch` handles SIGINT/SIGTERM itself so a service stop cannot interrupt a switch midway.

## State storage

`~/.local/share/agy-slot` is 0700. Metadata, config, watch state, and hold files are written atomically with 0600 permissions. The audit log is append-only JSONL. Secrets never enter these files.

## Platform matrix

| Platform | Live slot | Vault | Service | Process inspection |
|---|---|---|---|---|
| macOS | Keychain | Keychain chunks | launchd | `ps` |
| Linux desktop | secret-tool | secret-tool chunks | systemd user | `ps` |
| Linux headless | file token | AES-GCM file vault | systemd user | `ps` |
| Windows (preview) | file token | AES-GCM file vault | unsupported | stubbed |

## Exit codes

`0` success, `1` operation failed, `2` invalid command line (nothing was changed).
