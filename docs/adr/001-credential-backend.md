# ADR 001: Credential backend

## Status

Accepted

## Context

Antigravity keeps one live OAuth login in the OS keyring or, on headless Linux, a token file. Multiple account tools either copy tokens to plaintext files or replace the live slot. We need a default that preserves the OS keyring boundary while still supporting the headless server use case.

## Decision

1. Prefer OS keyring for both the live slot and the snapshot vault.
2. Chunk snapshot values before writing to the keyring and verify SHA-256 on read.
3. On systems without an available keyring, allow an explicit `file` backend using AES-GCM with a 32-byte master key at 0600.
4. Never store tokens in metadata JSON or audit logs.
5. macOS writes use `/usr/bin/security -i` stdin; Linux writes use `secret-tool` stdin.

## Consequences

- macOS and Linux desktop get strong at-rest protection without a global daemon.
- Headless file mode is explicitly lower assurance and documented as such.
- Keyring chunking adds a small number of extra keyring entries per account.
- Platform adapters must be contract-tested on each OS because command-line tool behavior differs.
