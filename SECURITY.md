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
- macOS uses `/usr/bin/security -i`; Linux uses `secret-tool` with stdin.
- The headless `file` backend encrypts snapshots with AES-GCM and keeps the master key at 0600.
- Switches hold an exclusive file lock, resave the current token, verify the readback identity and fingerprint, and restore the previous slot and scope file on failure.
- External commands use fixed executable paths and argument arrays; no shell interpolation.
- Audit records contain metadata only, never tokens.

## User responsibilities

- Use only Google accounts you personally own or are authorized to use.
- Do not share, pool, resell, or proxy Antigravity entitlements.
- Understand that automatic multi-account rotation may conflict with Google's terms and can lead to account suspension.
- Keep the operating system account and home directory private.
- Treat the headless `file` backend as lower assurance than an OS keyring.
