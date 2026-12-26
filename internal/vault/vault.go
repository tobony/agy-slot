// Package vault stores account snapshots as checksummed chunks on top of a
// secret.Store (OS keyring or encrypted files).
package vault

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/tobony/agy-slot/internal/secret"
)

const (
	// chunkSize is the raw byte count per chunk. Base64 expands it to 3200
	// characters, which keeps the whole `security -i` command line under
	// secret.MaxSecurityLine on macOS.
	chunkSize = 2400
	// maxChunks bounds what a manifest may claim so a corrupt or hostile
	// manifest cannot drive an unbounded read loop.
	maxChunks = 1024
	maxSize   = maxChunks * chunkSize
)

// ErrNotFound reports that no snapshot exists under the id.
var ErrNotFound = errors.New("vault item not found")

type manifest struct {
	Version int    `json:"version"`
	SHA256  string `json:"sha256"`
	Size    int    `json:"size"`
	Chunks  int    `json:"chunks"`
	// Gen names the chunk set this manifest points at. Each Put writes a
	// fresh generation, so the previous snapshot stays intact until the new
	// manifest is in place. Empty for snapshots written by early 0.1 builds.
	Gen string `json:"gen,omitempty"`
}

type Vault struct {
	store secret.Store
}

func New(store secret.Store) *Vault { return &Vault{store: store} }

func (v *Vault) StoreName() string { return v.store.Name() }

func manifestKey(id string) string { return "vault:" + id }

func chunkKey(id, gen string, n int) string {
	if gen == "" {
		return fmt.Sprintf("vault:%s:chunk:%d", id, n)
	}
	return fmt.Sprintf("vault:%s:g%s:chunk:%d", id, gen, n)
}

func newGen() (string, error) {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func validID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

func (m *manifest) valid() bool {
	if m.Version != 1 || m.Chunks < 0 || m.Size < 0 || m.Chunks > maxChunks || m.Size > maxSize {
		return false
	}
	for i := 0; i < len(m.Gen); i++ {
		c := m.Gen[i]
		if !(c >= 'a' && c <= 'f' || c >= '0' && c <= '9') {
			return false
		}
	}
	return len(m.Gen) <= 32
}

// Put stores data under id as a transaction: the new chunks are written under
// a fresh generation and read back, and only then is the manifest replaced.
// If any step fails the previous snapshot is still readable and the partial
// generation is removed.
func (v *Vault) Put(id string, data []byte) error {
	if !validID(id) {
		return errors.New("invalid vault id")
	}
	if len(data) > maxSize {
		return fmt.Errorf("snapshot too large (%d bytes)", len(data))
	}
	old, _ := v.readManifest(id)
	gen, err := newGen()
	if err != nil {
		return err
	}
	if old != nil && old.Gen == gen {
		return errors.New("vault generation collision; retry")
	}
	sum := sha256.Sum256(data)
	m := manifest{
		Version: 1,
		SHA256:  hex.EncodeToString(sum[:]),
		Size:    len(data),
		Chunks:  (len(data) + chunkSize - 1) / chunkSize,
		Gen:     gen,
	}
	abort := func(written int, cause error) error {
		for i := 0; i < written; i++ {
			_ = v.store.Delete(chunkKey(id, gen, i))
		}
		return cause
	}
	for i := 0; i < m.Chunks; i++ {
		start := i * chunkSize
		end := min(start+chunkSize, len(data))
		val := base64.StdEncoding.EncodeToString(data[start:end])
		if err := v.store.Set(chunkKey(id, gen, i), val); err != nil {
			return abort(i+1, fmt.Errorf("write chunk %d: %w", i, err))
		}
	}
	// Read the new generation back before pointing the manifest at it. Some
	// backends (notably `security -i`) do not report every failure.
	if _, err := v.readChunks(id, &m); err != nil {
		return abort(m.Chunks, fmt.Errorf("verify new snapshot: %w", err))
	}
	mb, err := json.Marshal(m)
	if err != nil {
		return abort(m.Chunks, err)
	}
	if err := v.store.Set(manifestKey(id), base64.StdEncoding.EncodeToString(mb)); err != nil {
		// The manifest write may or may not have landed. Only discard the
		// new chunks if the manifest provably still points elsewhere.
		if cur, rerr := v.readManifest(id); rerr == nil && (cur == nil || cur.Gen != gen) {
			return abort(m.Chunks, fmt.Errorf("write manifest: %w", err))
		}
		return fmt.Errorf("write manifest: %w", err)
	}
	if cur, err := v.readManifest(id); err != nil || cur == nil || cur.Gen != gen || cur.SHA256 != m.SHA256 {
		return errors.New("verify manifest: readback does not match what was written")
	}
	if old != nil && old.valid() {
		for i := 0; i < old.Chunks; i++ {
			_ = v.store.Delete(chunkKey(id, old.Gen, i))
		}
	}
	return nil
}

func (v *Vault) readChunks(id string, m *manifest) ([]byte, error) {
	out := make([]byte, 0, m.Size)
	for i := 0; i < m.Chunks; i++ {
		raw, ok, err := v.store.Get(chunkKey(id, m.Gen, i))
		if err != nil {
			return nil, fmt.Errorf("vault chunk %d: %w", i, err)
		}
		if !ok {
			return nil, fmt.Errorf("vault chunk %d missing", i)
		}
		b, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			// Do not wrap err: base64 errors are harmless, but keep chunk
			// content out of every message on principle.
			return nil, fmt.Errorf("vault chunk %d is not valid base64", i)
		}
		if len(out)+len(b) > m.Size {
			return nil, fmt.Errorf("vault size mismatch: more than %d bytes", m.Size)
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

func (v *Vault) Get(id string) ([]byte, error) {
	if !validID(id) {
		return nil, errors.New("invalid vault id")
	}
	m, err := v.readManifest(id)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, ErrNotFound
	}
	if !m.valid() {
		return nil, errors.New("unsupported or corrupt vault manifest")
	}
	return v.readChunks(id, m)
}

// Delete removes the snapshot. Chunks go first and the manifest last, so a
// failure leaves a manifest that a retry can still follow; the error is
// reported instead of leaving secret chunks silently orphaned.
func (v *Vault) Delete(id string) error {
	if !validID(id) {
		return errors.New("invalid vault id")
	}
	m, merr := v.readManifest(id)
	var errs []error
	if merr == nil && m != nil && m.valid() {
		for i := 0; i < m.Chunks; i++ {
			if err := v.store.Delete(chunkKey(id, m.Gen, i)); err != nil {
				errs = append(errs, fmt.Errorf("delete chunk %d: %w", i, err))
			}
		}
	} else if merr != nil || m != nil {
		// Unreadable manifest: sweep the legacy chunk names as far as they go.
		for i := 0; i < maxChunks; i++ {
			_, ok, err := v.store.Get(chunkKey(id, "", i))
			if err != nil || !ok {
				break
			}
			if err := v.store.Delete(chunkKey(id, "", i)); err != nil {
				errs = append(errs, fmt.Errorf("delete chunk %d: %w", i, err))
				break
			}
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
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
		return nil, errors.New("vault manifest is not valid base64")
	}
	var m manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, errors.New("vault manifest is not valid JSON")
	}
	return &m, nil
}
