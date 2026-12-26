package secret

import (
	"errors"
	"strings"
)

// ErrSecretToolUnavailable reports that secret-tool ran but could not reach a
// usable Secret Service (no D-Bus session, locked or missing collection).
var ErrSecretToolUnavailable = errors.New("secret-tool could not reach the Secret Service")

// ClassifySecretToolExit interprets a failed `secret-tool lookup` or `clear`.
// secret-tool exits 1 both for "no matching item" (silent) and for transport
// failures (with a diagnostic on stderr). Treating the latter as "not found"
// would make a switch believe the live login is absent and later clear it, so
// only a silent exit 1 counts as not found.
func ClassifySecretToolExit(exitCode int, stderr string) (notFound bool, err error) {
	msg := strings.TrimSpace(stderr)
	if exitCode == 1 && msg == "" {
		return true, nil
	}
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		msg = msg[:i]
	}
	if len(msg) > 200 {
		msg = msg[:200]
	}
	if msg == "" {
		return false, ErrSecretToolUnavailable
	}
	return false, errors.New(ErrSecretToolUnavailable.Error() + ": " + msg)
}
