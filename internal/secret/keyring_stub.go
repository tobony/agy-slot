//go:build !linux && !darwin

package secret

import (
	"errors"
	"fmt"
)

type KeyringStore struct{}

func NewKeyringStore() *KeyringStore { return &KeyringStore{} }
func (k *KeyringStore) Name() string { return "unsupported-keyring" }
func KeyringAvailable() bool         { return false }

func (k *KeyringStore) Get(key string) (string, bool, error) {
	return "", false, errors.New("OS keyring adapter is not available on this platform")
}
func (k *KeyringStore) Set(key, value string) error {
	return fmt.Errorf("OS keyring adapter is not available on this platform")
}
func (k *KeyringStore) Delete(key string) error {
	return fmt.Errorf("OS keyring adapter is not available on this platform")
}
