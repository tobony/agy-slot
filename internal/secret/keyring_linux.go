//go:build linux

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
	// A locked collection can raise an interactive unlock prompt; bound it so
	// a headless watch loop cannot hang.
	keyringTimeout = 60 * time.Second
)

// SecretToolPath resolves secret-tool, preferring the system locations over
// whatever happens to be first in PATH.
func SecretToolPath() (string, error) {
	for _, p := range []string{"/usr/bin/secret-tool", "/bin/secret-tool", "/usr/local/bin/secret-tool"} {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return exec.LookPath("secret-tool")
}

// SecretToolLookup returns the secret matching the attribute pairs.
func SecretToolLookup(attrs ...string) (string, bool, error) {
	out, code, stderr, err := runSecretTool("", append([]string{"lookup"}, attrs...)...)
	if err != nil {
		return "", false, err
	}
	if code != 0 {
		if nf, cerr := ClassifySecretToolExit(code, stderr); nf {
			return "", false, nil
		} else {
			return "", false, fmt.Errorf("secret-tool lookup: %w", cerr)
		}
	}
	return strings.TrimSuffix(out, "\n"), true, nil
}

// SecretToolStore writes value (via stdin, never argv) under the attributes.
func SecretToolStore(label, value string, attrs ...string) error {
	if value == "" {
		return errors.New("secret-tool store: refusing to store an empty value")
	}
	_, code, stderr, err := runSecretTool(value, append([]string{"store", "--label=" + label}, attrs...)...)
	if err != nil {
		return err
	}
	if code != 0 {
		_, cerr := ClassifySecretToolExit(code, firstNonEmptyLine(stderr, "store failed"))
		return fmt.Errorf("secret-tool store (exit %d): %w", code, cerr)
	}
	return nil
}

// SecretToolClear removes the matching items; nothing to remove is fine.
func SecretToolClear(attrs ...string) error {
	_, code, stderr, err := runSecretTool("", append([]string{"clear"}, attrs...)...)
	if err != nil {
		return err
	}
	if code != 0 {
		if nf, cerr := ClassifySecretToolExit(code, stderr); !nf {
			return fmt.Errorf("secret-tool clear: %w", cerr)
		}
	}
	return nil
}

func firstNonEmptyLine(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func runSecretTool(stdin string, args ...string) (stdout string, exitCode int, stderr string, err error) {
	path, err := SecretToolPath()
	if err != nil {
		return "", 0, "", fmt.Errorf("secret-tool not found: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), keyringTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return "", 0, "", errors.New("secret-tool timed out (is the keyring locked?)")
	}
	if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			return out.String(), ee.ExitCode(), errb.String(), nil
		}
		return "", 0, "", fmt.Errorf("secret-tool: %w", runErr)
	}
	return out.String(), 0, errb.String(), nil
}

type KeyringStore struct{}

func NewKeyringStore() *KeyringStore { return &KeyringStore{} }
func (k *KeyringStore) Name() string { return "secret-tool" }

// KeyringAvailable probes the Secret Service with a read-only lookup.
func KeyringAvailable() bool {
	if _, err := SecretToolPath(); err != nil {
		return false
	}
	_, _, err := SecretToolLookup("service", keyringService, "account", "__agy_slot_probe__")
	return err == nil
}

func (k *KeyringStore) Get(key string) (string, bool, error) {
	return SecretToolLookup("service", keyringService, "account", key)
}

func (k *KeyringStore) Set(key, value string) error {
	return SecretToolStore("agy-slot vault", value, "service", keyringService, "account", key)
}

func (k *KeyringStore) Delete(key string) error {
	return SecretToolClear("service", keyringService, "account", key)
}
