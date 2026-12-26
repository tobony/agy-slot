//go:build linux

package token

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

type KeyringLive struct{}

func NewKeyringLive() *KeyringLive  { return &KeyringLive{} }
func (k *KeyringLive) Name() string { return "secret-tool" }

func KeyringLiveAvailable() bool {
	_, err := exec.LookPath("secret-tool")
	return err == nil
}

func (k *KeyringLive) Read() (string, bool, error) {
	cmd := exec.Command("secret-tool", "lookup", "service", "gemini", "username", "antigravity")
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
			return "", false, nil
		}
		return "", false, fmt.Errorf("secret-tool lookup: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	v := strings.TrimSuffix(out.String(), "\n")
	return v, v != "", nil
}

func (k *KeyringLive) Write(raw string) error {
	cmd := exec.Command("secret-tool", "store", "--label=Password for 'antigravity' on 'gemini'", "service", "gemini", "username", "antigravity")
	cmd.Stdin = strings.NewReader(raw)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("secret-tool store: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	return nil
}

func (k *KeyringLive) Clear() error {
	cmd := exec.Command("secret-tool", "clear", "service", "gemini", "username", "antigravity")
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
