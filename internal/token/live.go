package token

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/tobony/agy-slot/internal/secret"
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

func New(p store.Paths, mode string) Live {
	switch strings.ToLower(mode) {
	case "file":
		return NewFileLive(p)
	case "keyring":
		return NewKeyringLive()
	case "auto", "":
		if KeyringLiveAvailable() && secret.KeyringAvailable() {
			return NewKeyringLive()
		}
		return NewFileLive(p)
	default:
		return NewFileLive(p)
	}
}
