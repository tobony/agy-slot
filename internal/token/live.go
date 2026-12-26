package token

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tobony/agy-slot/internal/store"
)

type Live interface {
	Name() string
	Read() (string, bool, error)
	Write(raw string) error
	Clear() error
}

type FileLive struct {
	base    string
	unified string
}

func NewFileLive(p store.Paths) *FileLive {
	return &FileLive{base: p.TokenFile, unified: p.TokenUnified}
}

func (f *FileLive) Name() string { return "file-token" }

func (f *FileLive) Read() (string, bool, error) {
	for _, path := range []string{f.unified, f.base} {
		b, err := os.ReadFile(path)
		if err == nil && strings.TrimSpace(string(b)) != "" {
			return strings.TrimSpace(string(b)), true, nil
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", false, err
		}
	}
	return "", false, nil
}

func (f *FileLive) Write(raw string) error {
	if raw == "" {
		return errors.New("refusing to write an empty token to the live slot")
	}
	path := f.base
	if _, err := os.Stat(f.unified); err == nil {
		path = f.unified
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return store.WriteFileAtomic(path, []byte(raw), 0o600)
}

func (f *FileLive) Clear() error {
	for _, path := range []string{f.unified, f.base} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// ValidMode reports whether mode is a recognised AGY_SLOT_BACKEND value.
func ValidMode(mode string) bool {
	switch strings.ToLower(mode) {
	case "", "auto", "file", "keyring":
		return true
	}
	return false
}

// New selects the live-slot adapter. vaultKeyring tells it which store the
// snapshot vault resolved to, so "auto" never splits the two (keyring vault
// with a plaintext live file, or the reverse).
func New(p store.Paths, mode string, vaultKeyring bool) (Live, error) {
	switch strings.ToLower(mode) {
	case "file":
		return NewFileLive(p), nil
	case "keyring":
		return NewKeyringLive(), nil
	case "auto", "":
		if vaultKeyring && KeyringLiveAvailable() {
			return NewKeyringLive(), nil
		}
		return NewFileLive(p), nil
	default:
		return nil, fmt.Errorf("unknown AGY_SLOT_BACKEND %q (want auto, keyring, or file)", mode)
	}
}
