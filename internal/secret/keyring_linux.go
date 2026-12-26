//go:build linux

package secret

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

const keyringService = "agy-slot-vault"

type KeyringStore struct{}

func NewKeyringStore() *KeyringStore { return &KeyringStore{} }
func (k *KeyringStore) Name() string { return "secret-tool" }

func KeyringAvailable() bool {
	if _, err := exec.LookPath("secret-tool"); err != nil {
		return false
	}
	cmd := exec.Command("secret-tool", "lookup", "service", keyringService, "account", "__agy_slot_probe__")
	var errb bytes.Buffer
	cmd.Stderr = &errb
	err := cmd.Run()
	if err == nil {
		return true
	}
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
		msg := strings.ToLower(errb.String())
		return !strings.Contains(msg, "dbus") && !strings.Contains(msg, "autolaunch") && !strings.Contains(msg, "display")
	}
	return false
}

func (k *KeyringStore) Get(key string) (string, bool, error) {
	cmd := exec.Command("secret-tool", "lookup", "service", keyringService, "account", key)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
			return "", false, nil
		}
		return "", false, fmt.Errorf("secret-tool lookup: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSuffix(out.String(), "\n"), true, nil
}

func (k *KeyringStore) Set(key, value string) error {
	cmd := exec.Command("secret-tool", "store", "--label=agy-slot vault", "service", keyringService, "account", key)
	cmd.Stdin = strings.NewReader(value)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("secret-tool store: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	return nil
}

func (k *KeyringStore) Delete(key string) error {
	cmd := exec.Command("secret-tool", "clear", "service", keyringService, "account", key)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
			return nil
		}
		return fmt.Errorf("secret-tool clear: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	return nil
}
