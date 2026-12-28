# Threat Model

## Assets

- Antigravity OAuth tokens and refresh tokens.
- `credential-user-scope` and other account-bound files.
- Account metadata, aliases, and audit history.
- Integrity of the active live slot.

## Trust boundaries

- Local user session: trusted to invoke the tool.
- OS keyring or encrypted file vault: durable secret store.
- Official `agy` binary and Antigravity app: external processes whose storage format and output may change.
- Google services: reachable only through official `agy` commands.

## Threats and controls

| Threat | Control |
|---|---|
| Token leaked through command line | Secrets are written via stdin to `security -i` or `secret-tool`; no `-w value` argv usage. |
| Secret splits across `security -i` lines and is echoed as an unknown command | Command line capped at 4000 bytes (tool buffer is 4096); vault chunks sized to fit; oversize values refused before the tool runs. |
| Command injection into `security -i` via newline or quote in a value | Only a quote-free character set is accepted in every field; no quoting is ever emitted. |
| Token leaked through logs | Logging is metadata only; token values never formatted. External text (agy output, backend errors) is redacted and truncated; `security -i` output is discarded. |
| Keyring read error mistaken for "no login", then rollback clears the real login | Read errors abort the switch before anything is written; `secret-tool` diagnostics are errors, not "not found". |
| Switching away from a login that exists nowhere else | Unsaved logins are refused without `--discard-current`; the outgoing account is re-saved first and the switch aborts if that fails. |
| Plaintext snapshot on disk | Keyring backend stores chunks in OS keyring; file backend encrypts with AES-GCM and keeps master key at 0600. |
| Partial switch leaves inconsistent state | Readback verification of the full token plus verified rollback of live slot and scope file on failure; a failed rollback is reported loudly. |
| Interrupted snapshot write destroys the previous snapshot | Generation-based chunk sets; the manifest is switched only after the new chunks read back correctly. |
| Concurrent switch or metadata race | Exclusive lock around all slot, vault, metadata, and settings mutations; state is re-read inside the lock. |
| Stale lock after a crash blocks every later command | Kernel-held locks (`flock`, `LockFileEx`) instead of a lock file's existence; bounded wait with a clear error. |
| Old agy process overwrites new slot | Bounded guardian re-applies the target only when the slot reverts to the account that was switched away from, and stores that process's token first. |
| Guardian fights a user login or a newer switch | Guardian decides under the lock; any other identity, a sign-out, or a newer `use` ends it. |
| Runaway automatic rotation | Single gate: hold → opt-in → eligible target → hourly limit, counted from two independent records; expiry-triggered switches use the same gate. |
| Misread quota output triggers a switch | Rows need exit status 0 and a 0–100 percentage; anything else is an error and no switch. The auth-expired heuristic applies only when no usage table parsed. |
| Probe leaves a plaintext token behind | Probe HOME is 0700 under the runtime tmpfs or data dir, removed after use; stale probe directories are swept. |
| Ciphertext swapped between file-vault entries | Storage key bound as AES-GCM additional data; token identity checked against the account before use. |
| Master key silently regenerated or raced | Never replaced once present; created with an exclusive hard link; symlinks and wrong sizes refused. |
| Data directory planted by another user | Must be absolute, a directory, and owned by the current user. |
| Unit-file injection through the executable path | systemd values are quoted with `%`/`$` neutralised; control characters refused. |
| Symlink or broad permissions on state | Data directory 0700; files written atomically with 0600. |
| Shell injection through external commands | Fixed binary paths and argument arrays; no shell execution with interpolated data. |
| Corrupt vault chunks | SHA-256 manifest and size verification. |
| Stale keyring marker blocks new agy logins | `guard` removes `antigravity-keyring-unavailable` in watch loop. |
| Isolated login disturbs the live account or leaves its temp HOME behind | `login` runs in a fresh 0700 HOME with a forced file token store, reads only the resulting token/scope, and removes the HOME on every exit path. The live slot is never touched. |
| Runtime reload interrupts active work or loops forever | Server restart requires explicitly reported zero active turns; unknown status skips. Paseo reload applies only to `idle` antigravity agents; `running` agents are skipped. |
| Login or reload leaks a token into output | Temp token is read into memory only, never printed, and the login subprocess output is not copied into logs. Reload reports only agent names and actions. |

## Residual risks

- Malware running as the same user can read the OS keyring and active token; no local tool can fully prevent that.
- The headless file backend has a master key readable by the same user, so it is only obfuscation against casual copying, not isolation from same-user malware.
- macOS Keychain may prompt if Unix ACLs differ from the official client; this must be validated on real machines.
- `agy` updates may change keyring schema, token file naming, or `agy usage` output.
- Automatic account rotation may violate Google policy or trigger account suspension.
- Guardian can re-apply the target account if the user deliberately signs back into the account they just switched away from through the official client while old agy PIDs remain; that is indistinguishable from an old process writing its token back. Any other login, a sign-out, or a new switch through agy-slot ends the guardian.
- Old PIDs are tracked by number. If a PID is reused by an unrelated process the guardian stays alive until its time bound, but it still only acts on the revert-to-previous-account condition.
- macOS: the 4096-byte line buffer of `security -i` and whether it reports failure through its exit status are assumptions drawn from the upstream tool's source and the equivalent 4096-byte guard in go-keyring; they were not verified on a Mac in this review. agy-slot does not rely on the exit status (every write is read back), but the size limit means an unusually large token cannot be written; the switch then fails cleanly.
- `auto` backend selection is evaluated per run. A session without keyring access (for example SSH) falls back to the file backend and will not see keyring-stored snapshots. Pin `AGY_SLOT_BACKEND` where sessions differ.
- Windows has no process inspection, so a switch cannot detect a running desktop app or terminal agy session there.
- File-vault values written by the first 0.1 builds are not bound to their key until rewritten.
- The audit log is append-only and not rotated.

## Security review checklist

- No secret in argv, env, logs, or tests.
- Keyring adapter uses stdin only.
- Rollback test passes with forced identity mismatch.
- Vault checksum test passes.
- File permissions verified at 0600 and directory at 0700.
- No network library imported by the module.
- Dependency set is standard library only.
