//go:build !linux && !darwin

package token

import "errors"

type KeyringLive struct{}

func NewKeyringLive() *KeyringLive  { return &KeyringLive{} }
func (k *KeyringLive) Name() string { return "unsupported-keyring" }
func KeyringLiveAvailable() bool    { return false }

func (k *KeyringLive) Read() (string, bool, error) {
	return "", false, errors.New("OS keyring live slot is not available on this platform")
}
func (k *KeyringLive) Write(raw string) error {
	return errors.New("OS keyring live slot is not available on this platform")
}
func (k *KeyringLive) Clear() error {
	return errors.New("OS keyring live slot is not available on this platform")
}
