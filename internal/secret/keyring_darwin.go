//go:build darwin

package secret

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	keyringService = "agy-slot-vault"
	securityPath   = "/usr/bin/security"
	// Keychain access may show an authorization prompt; allow time for it but
	// never hang a watch loop forever.
	keyringTimeout = 90 * time.Second
)

type KeyringStore struct{}

func NewKeyringStore() *KeyringStore { return &KeyringStore{} }
func (k *KeyringStore) Name() string { return "macos-keychain" }

func KeyringAvailable() bool {
	st, err := os.Stat(securityPath)
	return err == nil && !st.IsDir()
}

// SecurityAdd writes one generic password through `security -i` stdin. The
// tool's own output is deliberately dropped from the error: on a parse
// failure it can echo part of the command line, which contains the secret.
func SecurityAdd(service, account, label, value string) error {
	script, err := BuildSecurityAddScript(service, account, label, value)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), keyringTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, securityPath, "-i")
	cmd.Stdin = strings.NewReader(script)
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return errors.New("security add-generic-password timed out (is the keychain locked?)")
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return fmt.Errorf("security add-generic-password failed (exit %d)", ee.ExitCode())
		}
		return fmt.Errorf("security add-generic-password: %w", err)
	}
	return nil
}

// SecurityFind reads a generic password. Exit status 44 means "not found".
func SecurityFind(service, account string) (string, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), keyringTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, securityPath, "find-generic-password", "-s", service, "-a", account, "-w")
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", false, errors.New("security find-generic-password timed out (is the keychain locked?)")
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 44 {
			return "", false, nil
		}
		return "", false, fmt.Errorf("security find-generic-password: %w: %s", err, firstLine(errb.String()))
	}
	return strings.TrimSuffix(out.String(), "\n"), true, nil
}

// SecurityDelete removes a generic password; a missing item is not an error.
func SecurityDelete(service, account string) error {
	ctx, cancel := context.WithTimeout(context.Background(), keyringTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, securityPath, "delete-generic-password", "-s", service, "-a", account)
	var errb bytes.Buffer
	// stdout carries the deleted item's attributes; discard it.
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return errors.New("security delete-generic-password timed out (is the keychain locked?)")
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 44 {
			return nil
		}
		// security returns 45 for some not-found paths.
		if strings.Contains(strings.ToLower(errb.String()), "could not be found") {
			return nil
		}
		return fmt.Errorf("security delete-generic-password: %w: %s", err, firstLine(errb.String()))
	}
	return nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

func (k *KeyringStore) Get(key string) (string, bool, error) {
	return SecurityFind(keyringService, key)
}

func (k *KeyringStore) Set(key, value string) error {
	return SecurityAdd(keyringService, key, keyringService, value)
}

func (k *KeyringStore) Delete(key string) error {
	return SecurityDelete(keyringService, key)
}
