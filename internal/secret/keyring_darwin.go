//go:build darwin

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
func (k *KeyringStore) Name() string { return "macos-keychain" }

func KeyringAvailable() bool {
	_, err := exec.LookPath("/usr/bin/security")
	return err == nil
}

func quoteSecurity(s string) string {
	// Avoid quoting whenever possible. Vault keys and values are printable
	// base64/ASCII, and unquoted tokens are the safest input for security -i.
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("+/=_:.@-", r)) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func (k *KeyringStore) Get(key string) (string, bool, error) {
	cmd := exec.Command("/usr/bin/security", "find-generic-password", "-s", keyringService, "-a", key, "-w")
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 44 {
			return "", false, nil
		}
		return "", false, fmt.Errorf("security find-generic-password: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSuffix(out.String(), "\n"), true, nil
}

func (k *KeyringStore) Set(key, value string) error {
	script := fmt.Sprintf("add-generic-password -U -s %s -a %s -l %s -w %s\n",
		quoteSecurity(keyringService), quoteSecurity(key), quoteSecurity("agy-slot-vault"), quoteSecurity(value))
	cmd := exec.Command("/usr/bin/security", "-i")
	cmd.Stdin = strings.NewReader(script)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("security -i add: %w: %s %s", err, strings.TrimSpace(out.String()), strings.TrimSpace(errb.String()))
	}
	return nil
}

func (k *KeyringStore) Delete(key string) error {
	cmd := exec.Command("/usr/bin/security", "delete-generic-password", "-s", keyringService, "-a", key)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 44 {
			return nil
		}
		// security returns 45 for some not-found paths.
		if strings.Contains(strings.ToLower(errb.String()), "could not be found") {
			return nil
		}
		return fmt.Errorf("security delete-generic-password: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	return nil
}
