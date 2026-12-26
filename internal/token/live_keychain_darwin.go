//go:build darwin

package token

import (
	"encoding/hex"
	"errors"
	"strings"

	"github.com/tobony/agy-slot/internal/core"
	"github.com/tobony/agy-slot/internal/secret"
)

const liveService = "gemini"

var liveAccounts = []string{"antigravity-unified", "antigravity"}

type KeyringLive struct{}

func NewKeyringLive() *KeyringLive  { return &KeyringLive{} }
func (k *KeyringLive) Name() string { return "macos-keychain" }

func KeyringLiveAvailable() bool { return secret.KeyringAvailable() }

// read returns the first populated live entry and the account it lives under.
func (k *KeyringLive) read() (value, account string, ok bool, err error) {
	for _, acct := range liveAccounts {
		v, found, err := secret.SecurityFind(liveService, acct)
		if err != nil {
			return "", "", false, err
		}
		if !found || v == "" {
			continue
		}
		return decodeSecurityHex(v), acct, true, nil
	}
	return "", "", false, nil
}

// decodeSecurityHex undoes the hex form `security -w` prints for values that
// contain non-printable bytes.
func decodeSecurityHex(v string) string {
	if len(v)%2 != 0 {
		return v
	}
	b, err := hex.DecodeString(v)
	if err != nil {
		return v
	}
	if s := string(b); strings.HasPrefix(s, "{") || strings.HasPrefix(s, "go-keyring-") {
		return s
	}
	return v
}

func (k *KeyringLive) Read() (string, bool, error) {
	v, _, ok, err := k.read()
	return v, ok, err
}

func (k *KeyringLive) Write(raw string) error {
	if raw == "" {
		return errors.New("refusing to write an empty token to the live slot")
	}
	// Write to the entry the official client is currently using. A lookup
	// error must not be mistaken for "absent": that would create a second
	// entry under the other account name.
	_, acct, ok, err := k.read()
	if err != nil {
		return err
	}
	if !ok {
		acct = liveAccounts[0]
	}
	return secret.SecurityAdd(liveService, acct, liveService, core.EncodeKeyringValue(raw))
}

func (k *KeyringLive) Clear() error {
	var errs []error
	for _, acct := range liveAccounts {
		if err := secret.SecurityDelete(liveService, acct); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
