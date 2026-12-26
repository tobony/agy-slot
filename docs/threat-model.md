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
| Token leaked through logs | Logging is metadata only; token values never formatted. |
| Plaintext snapshot on disk | Keyring backend stores chunks in OS keyring; file backend encrypts with AES-GCM and keeps master key at 0600. |
| Partial switch leaves inconsistent state | Readback verification plus rollback of live slot and scope file on failure. |
| Concurrent switch race | Exclusive file lock around all slot mutations. |
| Old agy process overwrites new slot | Bounded guardian re-applies target while old PIDs are alive. |
| Symlink or broad permissions on state | Data directory 0700; files written atomically with 0600. |
| Shell injection through external commands | Fixed binary paths and argument arrays; no shell execution with interpolated data. |
| Corrupt vault chunks | SHA-256 manifest and size verification. |
| Stale keyring marker blocks new agy logins | `guard` removes `antigravity-keyring-unavailable` in watch loop. |

## Residual risks

- Malware running as the same user can read the OS keyring and active token; no local tool can fully prevent that.
- The headless file backend has a master key readable by the same user, so it is only obfuscation against casual copying, not isolation from same-user malware.
- macOS Keychain may prompt if Unix ACLs differ from the official client; this must be validated on real machines.
- `agy` updates may change keyring schema, token file naming, or `agy usage` output.
- Automatic account rotation may violate Google policy or trigger account suspension.
- Guardian can re-apply the target account if the user signs into another *saved* account through the official client while old agy PIDs remain. It exits on clearing or unsaved login and on a new switch through agy-slot.

## Security review checklist

- No secret in argv, env, logs, or tests.
- Keyring adapter uses stdin only.
- Rollback test passes with forced identity mismatch.
- Vault checksum test passes.
- File permissions verified at 0600 and directory at 0700.
- No network library imported by the module.
- Dependency set is standard library only.
