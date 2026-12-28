# Security Policy

## Supported scope

`agy-slot` runs as the local user and manages local Antigravity login sessions. It does not run a server, proxy, or remote relay.

## Reporting a vulnerability

Please do not open a public issue for a credential exposure or privilege boundary bug. Report it privately to the repository owner first. Include the version, platform, reproduction steps, and whether a real token could have been exposed.

## Threat model summary

In scope:

- Secret exposure through argv, environment variables, logs, crash output, or plaintext files.
- Keyring or vault integrity failure during a switch.
- Rollback failure after a partial switch.
- Symlink or permission attacks on local state and temp files.
- Command injection through external tool invocation.
- Supply chain risk in build and release artifacts.

Out of scope:

- Malware already running as the same OS user (it can read the OS keyring and the live session).
- Google account policy decisions or account suspension.
- Compromise of the official `agy` binary or the user's Google account.

## Design controls

- OS keyring snapshots are chunked, checksummed, and written only through stdin-based adapters.
- macOS uses `/usr/bin/security -i`. Every field on the command line must come from a quote-free character set (values are base64 or go-keyring encoded), and the line is capped at 4000 bytes, below the tool's 4096-byte line buffer. Anything else is refused before the tool runs. The tool's output is never copied into an error message.
- Linux uses `secret-tool` with stdin. A failing `secret-tool` that prints a diagnostic is an error, never "no such item".
- Keyring commands run with a timeout so a locked keyring cannot hang a watch loop.
- A snapshot is replaced as a transaction: new chunks are written under a fresh generation and read back, then the manifest is switched. A failed write leaves the previous snapshot readable.
- The headless `file` backend encrypts snapshots with AES-GCM, binds each value to its storage key as authenticated data, and keeps the master key at 0600. A damaged master key is reported, never regenerated.
- Switches hold an exclusive lock (`flock` on Unix, `LockFileEx` on Windows; both are released by the OS if the process dies). Inside the lock a switch re-reads the metadata, refuses to proceed if the current login cannot be read or preserved, verifies that the snapshot's token belongs to the target account before writing, verifies the full token after writing, and restores the previous slot and scope file on failure. The restore is itself verified, and a failed restore is reported as `ROLLBACK FAILED` on stderr and in the audit log.
- All metadata and settings updates take the same lock.
- External commands use absolute executable paths where the platform has one and argument arrays; no shell interpolation. Account aliases are restricted to a conservative character set.
- Audit records contain metadata only. Text that originates outside agy-slot (agy output, backend errors) is redacted and truncated before it is logged or shown.
- Automatic switching is fail-closed: unknown `agy usage` output, an unreadable hold file, or an unreadable audit log all resolve to "do not switch".
- `agy-slot login` uses an isolated temporary HOME and captures only the resulting token and scope snapshot; it never modifies the live login or shared conversation/settings state.
- Runtime reload is fail-safe: `agy server` is restarted only when status explicitly reports zero active turns, and Paseo reloads only `idle` antigravity agents. Unknown or active state is left untouched.

## User responsibilities

- Use only Google accounts you personally own or are authorized to use.
- Do not share, pool, resell, or proxy Antigravity entitlements.
- Understand that automatic multi-account rotation may conflict with Google's terms and can lead to account suspension.
- Keep the operating system account and home directory private.
- Treat the headless `file` backend as lower assurance than an OS keyring.
