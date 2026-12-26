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

The snapshot JSON is stored in a chunked vault. Chunk values are base64 so all secret-store adapters receive printable strings. The manifest contains SHA-256, size, and chunk count. Writes put chunks first, then the manifest; reads verify size and checksum.

## Switch transaction

```text
validate account and snapshot
  -> inspect running processes
  -> optional dry-run plan
  -> acquire exclusive lock
  -> capture current live slot and scope file
  -> resave current token into its snapshot
  -> stop desktop app if --restart-app
  -> write target token to live slot
  -> read back and verify email and fingerprint
  -> apply scope file
  -> save metadata and audit
  -> relaunch app if requested
  -> start bounded guardian if old agy processes remain
```

Any failure after the live-slot write rolls back the previous slot and scope file.

## Process handling

- Desktop app: optional stop and relaunch only with `--restart-app`.
- Terminal `agy`: never terminated. The user is told to finish and reopen with `agy -c`.
- Guardian: short-lived detached process for at most the configured bound. It only runs while old agy PIDs are alive, re-applies the target snapshot if an old process overwrites the slot, and exits if the user cleared or replaced the login with an unsaved account.

## Quota probing

- Current account: `agy usage`.
- Other accounts: temporary HOME, token file written with 0600, environment `AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1`, then `agy usage`. The temporary directory is removed.
- Parser accepts the documented four-column tab-separated output. Parse failure is fail-safe and does not switch.

## State storage

`~/.local/share/agy-slot` is 0700. Metadata, config, watch state, and hold files are written atomically with 0600 permissions. The audit log is append-only JSONL. Secrets never enter these files.

## Platform matrix

| Platform | Live slot | Vault | Service | Process inspection |
|---|---|---|---|---|
| macOS | Keychain | Keychain chunks | launchd | `ps` |
| Linux desktop | secret-tool | secret-tool chunks | systemd user | `ps` |
| Linux headless | file token | AES-GCM file vault | systemd user | `ps` |
| Windows (preview) | file token | AES-GCM file vault | unsupported | stubbed |
