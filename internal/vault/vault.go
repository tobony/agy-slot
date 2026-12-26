package vault

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/tobony/agy-slot/internal/secret"
)

const chunkSize = 3000

type manifest struct {
	Version int    `json:"version"`
	SHA256  string `json:"sha256"`
	Size    int    `json:"size"`
	Chunks  int    `json:"chunks"`
}

type Vault struct {
	store secret.Store
}

func New(store secret.Store) *Vault { return &Vault{store: store} }

func (v *Vault) StoreName() string { return v.store.Name() }

func manifestKey(id string) string     { return "vault:" + id }
func chunkKey(id string, n int) string { return fmt.Sprintf("vault:%s:chunk:%d", id, n) }

func (v *Vault) Put(id string, data []byte) error {
	if id == "" {
		return errors.New("empty vault id")
	}
	sum := sha256.Sum256(data)
	m := manifest{
		Version: 1,
		SHA256:  hex.EncodeToString(sum[:]),
		Size:    len(data),
		Chunks:  (len(data) + chunkSize - 1) / chunkSize,
	}
	old, _ := v.readManifest(id)
	for i := 0; i < m.Chunks; i++ {
		start := i * chunkSize
		end := start + chunkSize
		if end > len(data) {
			end = len(data)
		}
		val := base64.StdEncoding.EncodeToString(data[start:end])
		if err := v.store.Set(chunkKey(id, i), val); err != nil {
			return fmt.Errorf("write chunk %d: %w", i, err)
		}
	}
	mb, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := v.store.Set(manifestKey(id), base64.StdEncoding.EncodeToString(mb)); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	if old != nil && old.Chunks > m.Chunks {
		for i := m.Chunks; i < old.Chunks; i++ {
			_ = v.store.Delete(chunkKey(id, i))
		}
	}
	return nil
}

func (v *Vault) Get(id string) ([]byte, error) {
	m, err := v.readManifest(id)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, fmt.Errorf("vault item %q not found", id)
	}
	if m.Version != 1 || m.Chunks < 0 || m.Size < 0 {
		return nil, errors.New("unsupported vault manifest")
	}
	var out []byte
	for i := 0; i < m.Chunks; i++ {
		raw, ok, err := v.store.Get(chunkKey(id, i))
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("vault chunk %d missing", i)
		}
		b, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			return nil, fmt.Errorf("vault chunk %d: %w", i, err)
		}
		out = append(out, b...)
	}
	if len(out) != m.Size {
		return nil, fmt.Errorf("vault size mismatch: got %d want %d", len(out), m.Size)
	}
	sum := sha256.Sum256(out)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), m.SHA256) {
		return nil, errors.New("vault checksum mismatch")
	}
	return out, nil
}

func (v *Vault) Delete(id string) error {
	m, _ := v.readManifest(id)
	if m != nil {
		for i := 0; i < m.Chunks; i++ {
			_ = v.store.Delete(chunkKey(id, i))
		}
	}
	return v.store.Delete(manifestKey(id))
}

func (v *Vault) readManifest(id string) (*manifest, error) {
	raw, ok, err := v.store.Get(manifestKey(id))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, err
	}
	var m manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}
