//go:build darwin

package token

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"os/exec"
	"strings"

	"github.com/tobony/agy-slot/internal/core"
)

type KeyringLive struct{}

func NewKeyringLive() *KeyringLive  { return &KeyringLive{} }
func (k *KeyringLive) Name() string { return "macos-keychain" }

func KeyringLiveAvailable() bool {
	_, err := exec.LookPath("/usr/bin/security")
	return err == nil
}

func quoteSecurity(s string) string {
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

func findAccount() string {
	for _, acct := range []string{"antigravity-unified", "antigravity"} {
		cmd := exec.Command("/usr/bin/security", "find-generic-password", "-s", "gemini", "-a", acct)
		if cmd.Run() == nil {
			return acct
		}
	}
	return "antigravity-unified"
}

func (k *KeyringLive) Read() (string, bool, error) {
	for _, acct := range []string{"antigravity-unified", "antigravity"} {
		cmd := exec.Command("/usr/bin/security", "find-generic-password", "-s", "gemini", "-a", acct, "-w")
		var out, errb bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errb
		if err := cmd.Run(); err != nil {
			if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 44 {
				continue
			}
			return "", false, fmt.Errorf("security find-generic-password: %w: %s", err, strings.TrimSpace(errb.String()))
		}
		v := strings.TrimSuffix(out.String(), "\n")
		if v != "" {
			if len(v)%2 == 0 {
				if b, err := hex.DecodeString(v); err == nil {
					s := string(b)
					if strings.HasPrefix(s, "{") || strings.HasPrefix(s, "go-keyring-") {
						v = s
					}
				}
			}
			return v, true, nil
		}
	}
	return "", false, nil
}

func (k *KeyringLive) Write(raw string) error {
	acct := findAccount()
	val := core.EncodeKeyringValue(raw)
	script := fmt.Sprintf("add-generic-password -U -s gemini -a %s -l gemini -w %s\n", quoteSecurity(acct), quoteSecurity(val))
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

func (k *KeyringLive) Clear() error {
	for _, acct := range []string{"antigravity-unified", "antigravity"} {
		cmd := exec.Command("/usr/bin/security", "delete-generic-password", "-s", "gemini", "-a", acct)
		_ = cmd.Run()
	}
	return nil
}
