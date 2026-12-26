package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
)

type Store interface {
	Name() string
	Get(key string) (string, bool, error)
	Set(key, value string) error
	Delete(key string) error
}

type MemStore struct {
	mu sync.RWMutex
	m  map[string]string
}

func NewMemStore() *MemStore { return &MemStore{m: map[string]string{}} }

func (m *MemStore) Name() string { return "memory" }

func (m *MemStore) Get(key string) (string, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.m[key]
	return v, ok, nil
}

func (m *MemStore) Set(key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.m[key] = value
	return nil
}

func (m *MemStore) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.m, key)
	return nil
}

// FileStore is an encrypted local fallback for systems without an OS keyring.
// It is intentionally explicit: the caller must choose it or allow auto fallback.
type FileStore struct {
	dir string
	gcm cipher.AEAD
}

func NewFileStore(dir string, key []byte) (*FileStore, error) {
	if len(key) != 32 {
		return nil, errors.New("vault key must be 32 bytes")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(dir, 0o700)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &FileStore{dir: dir, gcm: gcm}, nil
}

func (f *FileStore) Name() string { return "file-vault" }

func (f *FileStore) path(key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(f.dir, hex.EncodeToString(sum[:16])+".bin")
}

// fileMagic prefixes values sealed with the storage key bound as additional
// authenticated data. Binding the key means a ciphertext copied over another
// entry (chunk swap, or one account's snapshot over another's) fails to open.
// Values written by the first 0.1 builds have no prefix and no binding; they
// are still readable and are upgraded the next time they are written.
var fileMagic = []byte("AGS1")

func (f *FileStore) Get(key string) (string, bool, error) {
	b, err := os.ReadFile(f.path(key))
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	ns := f.gcm.NonceSize()
	if len(b) >= len(fileMagic)+ns && string(b[:len(fileMagic)]) == string(fileMagic) {
		body := b[len(fileMagic):]
		if plain, err := f.gcm.Open(nil, body[:ns], body[ns:], []byte(key)); err == nil {
			return string(plain), true, nil
		}
	}
	if len(b) < ns {
		return "", false, errCorruptValue
	}
	plain, err := f.gcm.Open(nil, b[:ns], b[ns:], nil)
	if err != nil {
		return "", false, errCorruptValue
	}
	return string(plain), true, nil
}

var errCorruptValue = errors.New("vault value is corrupt or was encrypted with a different master key")

func (f *FileStore) Set(key, value string) error {
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		return err
	}
	nonce := make([]byte, f.gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	out := make([]byte, 0, len(fileMagic)+len(nonce)+len(value)+f.gcm.Overhead())
	out = append(out, fileMagic...)
	out = append(out, nonce...)
	out = f.gcm.Seal(out, nonce, []byte(value), []byte(key))
	return writePrivate(f.path(key), out)
}

func (f *FileStore) Delete(key string) error {
	err := os.Remove(f.path(key))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func writePrivate(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".vault-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// LoadOrCreateMasterKey returns the 32-byte file-vault key, creating it on
// first use. An existing key is never replaced: a file of the wrong size is an
// error (regenerating would silently orphan every stored snapshot), and
// creation uses a hard link so two racing processes agree on one key.
func LoadOrCreateMasterKey(path string) ([]byte, error) {
	if key, err := readMasterKey(path); err == nil {
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".master-*")
	if err != nil {
		return nil, err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return nil, err
	}
	if _, err := tmp.Write(key); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	// Link fails if path already exists, so the first creator wins.
	if err := os.Link(name, path); err != nil {
		if existing, rerr := readMasterKey(path); rerr == nil {
			return existing, nil
		}
		return nil, fmt.Errorf("create master key: %w", err)
	}
	return key, nil
}

func readMasterKey(path string) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("master key %s is not a regular file; refusing to use it", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) != 32 {
		return nil, fmt.Errorf("master key %s is damaged (%d bytes, want 32); refusing to replace it because existing snapshots would become unreadable. Restore it from backup, or move it and the vault directory away to start over", path, len(b))
	}
	if runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(path, 0o600); err != nil {
			return nil, fmt.Errorf("master key %s has unsafe permissions %o and could not be fixed: %w", path, st.Mode().Perm(), err)
		}
	}
	return b, nil
}
