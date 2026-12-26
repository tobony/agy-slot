//go:build linux

package token

import (
	"errors"

	"github.com/tobony/agy-slot/internal/secret"
)

type KeyringLive struct{}

func NewKeyringLive() *KeyringLive  { return &KeyringLive{} }
func (k *KeyringLive) Name() string { return "secret-tool" }

func KeyringLiveAvailable() bool {
	_, err := secret.SecretToolPath()
	return err == nil
}

var liveAttrs = []string{"service", "gemini", "username", "antigravity"}

func (k *KeyringLive) Read() (string, bool, error) {
	v, ok, err := secret.SecretToolLookup(liveAttrs...)
	if err != nil {
		return "", false, err
	}
	return v, ok && v != "", nil
}

func (k *KeyringLive) Write(raw string) error {
	if raw == "" {
		return errors.New("refusing to write an empty token to the live slot")
	}
	return secret.SecretToolStore("Password for 'antigravity' on 'gemini'", raw, liveAttrs...)
}

func (k *KeyringLive) Clear() error {
	return secret.SecretToolClear(liveAttrs...)
}
