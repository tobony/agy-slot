package secret

import (
	"errors"
	"fmt"
)

// MaxSecurityLine is the longest command line we hand to `security -i`.
// The tool reads commands with a fixed 4096-byte line buffer; a longer line is
// split and its tail (secret material) is then parsed as a second command and
// echoed in the error output. Staying well below the limit avoids that.
const MaxSecurityLine = 4000

// ErrSecurityValueTooLarge reports a value that cannot be written through
// `security -i` without exceeding its line buffer.
var ErrSecurityValueTooLarge = errors.New("value is too large for the macOS security stdin interface")

// ErrSecurityUnsafeValue reports a field that contains characters outside the
// unquoted-safe set. The message never includes the offending value.
var ErrSecurityUnsafeValue = errors.New("value contains characters that cannot be passed safely to the macOS security stdin interface")

func securitySafe(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '+', c == '/', c == '=', c == '_', c == ':', c == '.', c == '@', c == '-':
		default:
			return false
		}
	}
	return true
}

// BuildSecurityAddScript returns the single `add-generic-password` line fed to
// `/usr/bin/security -i` on stdin. Every field must consist solely of
// characters that need no quoting, so the tool's tokenizer can never see a
// quote, backslash, whitespace, or newline taken from secret data. Callers
// encode values (base64 or the go-keyring encodings) before calling.
func BuildSecurityAddScript(service, account, label, value string) (string, error) {
	for _, f := range []struct{ name, v string }{{"service", service}, {"account", account}, {"label", label}} {
		if !securitySafe(f.v) || f.v[0] == '-' {
			return "", fmt.Errorf("keychain %s: %w", f.name, ErrSecurityUnsafeValue)
		}
	}
	if !securitySafe(value) || value[0] == '-' {
		return "", ErrSecurityUnsafeValue
	}
	line := "add-generic-password -U -s " + service + " -a " + account + " -l " + label + " -w " + value + "\n"
	if len(line) > MaxSecurityLine {
		return "", ErrSecurityValueTooLarge
	}
	return line, nil
}
