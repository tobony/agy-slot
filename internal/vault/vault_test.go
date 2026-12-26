package vault

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tobony/agy-slot/internal/secret"
)

// mapStore is a scriptable secret.Store.
type mapStore struct {
	m         map[string]string
	failSet   func(key string, n int) bool // n = 1-based Set call count
	dropSet   func(key string) bool        // report success but store nothing
	failDel   bool
	setCalls  int
	failedGet string
}

func newMapStore() *mapStore { return &mapStore{m: map[string]string{}} }

func (s *mapStore) Name() string { return "test" }
func (s *mapStore) Get(k string) (string, bool, error) {
	if s.failedGet != "" && strings.Contains(k, s.failedGet) {
		return "", false, errors.New("backend unavailable")
	}
	v, ok := s.m[k]
	return v, ok, nil
}
func (s *mapStore) Set(k, v string) error {
	s.setCalls++
	if s.failSet != nil && s.failSet(k, s.setCalls) {
		return errors.New("injected set failure")
	}
	if s.dropSet != nil && s.dropSet(k) {
		return nil
	}
	s.m[k] = v
	return nil
}
func (s *mapStore) Delete(k string) error {
	if s.failDel {
		return errors.New("injected delete failure")
	}
	delete(s.m, k)
	return nil
}

func (s *mapStore) chunkKeys() []string {
	var out []string
	for k := range s.m {
		if strings.Contains(k, ":chunk:") {
			out = append(out, k)
		}
	}
	return out
}

func payload(n int, seed byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = seed + byte(i%251)
	}
	return b
}

func TestVaultRoundTripSizes(t *testing.T) {
	for _, n := range []int{0, 1, chunkSize - 1, chunkSize, chunkSize + 1, 3*chunkSize + 17} {
		st := newMapStore()
		v := New(st)
		data := payload(n, 1)
		if err := v.Put("abc", data); err != nil {
			t.Fatalf("n=%d put: %v", n, err)
		}
		got, err := v.Get("abc")
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("n=%d get: err=%v", n, err)
		}
		want := (n + chunkSize - 1) / chunkSize
		if len(st.chunkKeys()) != want {
			t.Fatalf("n=%d: %d chunks, want %d", n, len(st.chunkKeys()), want)
		}
	}
}

func TestVaultDetectsTampering(t *testing.T) {
	st := newMapStore()
	v := New(st)
	data := payload(4*chunkSize, 3)
	if err := v.Put("abc", data); err != nil {
		t.Fatal(err)
	}
	keys := st.chunkKeys()
	var k0, k1 string
	for _, k := range keys {
		if strings.HasSuffix(k, ":chunk:0") {
			k0 = k
		}
		if strings.HasSuffix(k, ":chunk:1") {
			k1 = k
		}
	}
	orig0, orig1 := st.m[k0], st.m[k1]

	st.m[k1] = "AAAA" // wrong content and size
	if _, err := v.Get("abc"); err == nil {
		t.Fatal("size tamper not detected")
	}
	st.m[k0], st.m[k1] = orig1, orig0 // reorder: same size, different hash
	if _, err := v.Get("abc"); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("reorder not detected: %v", err)
	}
	st.m[k0], st.m[k1] = orig0, "!!not base64!!"
	if _, err := v.Get("abc"); err == nil {
		t.Fatal("bad base64 not detected")
	}
	delete(st.m, k1)
	if _, err := v.Get("abc"); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing chunk not detected: %v", err)
	}
	st.m[k1] = orig1
	if got, err := v.Get("abc"); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("restored snapshot unreadable: %v", err)
	}
}

func TestVaultPutFailureKeepsPreviousSnapshot(t *testing.T) {
	old := payload(3*chunkSize, 5)
	newer := payload(3*chunkSize, 9)
	// Fail at every possible write position of the second Put.
	for failAt := 1; failAt <= 4; failAt++ {
		st := newMapStore()
		v := New(st)
		if err := v.Put("abc", old); err != nil {
			t.Fatal(err)
		}
		base := st.setCalls
		st.failSet = func(_ string, n int) bool { return n == base+failAt }
		if err := v.Put("abc", newer); err == nil {
			t.Fatalf("failAt=%d: expected error", failAt)
		}
		st.failSet = nil
		got, err := v.Get("abc")
		if err != nil || !bytes.Equal(got, old) {
			t.Fatalf("failAt=%d: previous snapshot lost: %v", failAt, err)
		}
		if n := len(st.chunkKeys()); n != 3 {
			t.Fatalf("failAt=%d: %d chunks left, want 3 (partial generation not cleaned)", failAt, n)
		}
		// And the vault still accepts a later successful write.
		if err := v.Put("abc", newer); err != nil {
			t.Fatal(err)
		}
		if got, _ := v.Get("abc"); !bytes.Equal(got, newer) {
			t.Fatal("retry did not take effect")
		}
	}
}

func TestVaultPutDetectsSilentlyDroppedWrite(t *testing.T) {
	st := newMapStore()
	v := New(st)
	old := payload(chunkSize+10, 1)
	if err := v.Put("abc", old); err != nil {
		t.Fatal(err)
	}
	// A backend that reports success without storing (what an unchecked
	// `security -i` failure looks like).
	st.dropSet = func(k string) bool { return strings.HasSuffix(k, ":chunk:1") }
	if err := v.Put("abc", payload(2*chunkSize, 2)); err == nil {
		t.Fatal("dropped chunk write not detected")
	}
	st.dropSet = func(k string) bool { return !strings.Contains(k, ":chunk:") }
	if err := v.Put("abc", payload(2*chunkSize, 2)); err == nil {
		t.Fatal("dropped manifest write not detected")
	}
	st.dropSet = nil
	if got, err := v.Get("abc"); err != nil || !bytes.Equal(got, old) {
		t.Fatalf("previous snapshot lost: %v", err)
	}
}

func TestVaultOverwriteRemovesOldGeneration(t *testing.T) {
	st := newMapStore()
	v := New(st)
	if err := v.Put("abc", payload(5*chunkSize, 1)); err != nil {
		t.Fatal(err)
	}
	small := payload(10, 2)
	if err := v.Put("abc", small); err != nil {
		t.Fatal(err)
	}
	if n := len(st.chunkKeys()); n != 1 {
		t.Fatalf("%d chunks remain, want 1", n)
	}
	if got, _ := v.Get("abc"); !bytes.Equal(got, small) {
		t.Fatal("mismatch")
	}
	if err := v.Delete("abc"); err != nil {
		t.Fatal(err)
	}
	if len(st.m) != 0 {
		t.Fatalf("delete left entries: %v", st.m)
	}
	if _, err := v.Get("abc"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if err := v.Delete("abc"); err != nil {
		t.Fatalf("deleting a missing item: %v", err)
	}
}

func TestVaultReadsLegacyLayout(t *testing.T) {
	// Snapshots written before generations existed: chunk keys without a
	// generation and 3000-byte chunks.
	st := newMapStore()
	data := payload(7000, 4)
	const legacyChunk = 3000
	n := 0
	for start := 0; start < len(data); start += legacyChunk {
		end := min(start+legacyChunk, len(data))
		st.m[fmt.Sprintf("vault:abc:chunk:%d", n)] = base64.StdEncoding.EncodeToString(data[start:end])
		n++
	}
	sum := fmt.Sprintf("%x", sha256sum(data))
	mb, _ := json.Marshal(map[string]any{"version": 1, "sha256": sum, "size": len(data), "chunks": n})
	st.m["vault:abc"] = base64.StdEncoding.EncodeToString(mb)

	v := New(st)
	got, err := v.Get("abc")
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("legacy read: %v", err)
	}
	// Rewriting migrates and removes the legacy chunks.
	if err := v.Put("abc", data); err != nil {
		t.Fatal(err)
	}
	for k := range st.m {
		if strings.HasPrefix(k, "vault:abc:chunk:") {
			t.Fatalf("legacy chunk %s not removed", k)
		}
	}
	if err := v.Delete("abc"); err != nil || len(st.m) != 0 {
		t.Fatalf("delete: %v %v", err, st.m)
	}
}

func TestVaultRejectsHostileManifest(t *testing.T) {
	for _, m := range []map[string]any{
		{"version": 1, "sha256": "00", "size": 1, "chunks": 1 << 30},
		{"version": 1, "sha256": "00", "size": -1, "chunks": 1},
		{"version": 1, "sha256": "00", "size": 1, "chunks": -1},
		{"version": 2, "sha256": "00", "size": 1, "chunks": 1},
		{"version": 1, "sha256": "00", "size": 1 << 40, "chunks": 1},
		{"version": 1, "sha256": "00", "size": 1, "chunks": 1, "gen": "../../x"},
	} {
		st := newMapStore()
		mb, _ := json.Marshal(m)
		st.m["vault:abc"] = base64.StdEncoding.EncodeToString(mb)
		if _, err := New(st).Get("abc"); err == nil {
			t.Fatalf("manifest %v accepted", m)
		}
	}
	st := newMapStore()
	st.m["vault:abc"] = "%%%"
	if _, err := New(st).Get("abc"); err == nil {
		t.Fatal("garbage manifest accepted")
	}
	// A chunk larger than the manifest says must not be buffered blindly.
	mb, _ := json.Marshal(map[string]any{"version": 1, "sha256": "00", "size": 4, "chunks": 1})
	st.m["vault:abc"] = base64.StdEncoding.EncodeToString(mb)
	st.m["vault:abc:chunk:0"] = base64.StdEncoding.EncodeToString(payload(100, 1))
	if _, err := New(st).Get("abc"); err == nil || !strings.Contains(err.Error(), "size mismatch") {
		t.Fatalf("oversized chunk: %v", err)
	}
}

func TestVaultInvalidIDsAndBackendErrors(t *testing.T) {
	st := newMapStore()
	v := New(st)
	for _, id := range []string{"", "a:b", "a b", "a/b", strings.Repeat("a", 65), "a\nb"} {
		if err := v.Put(id, []byte("x")); err == nil {
			t.Fatalf("id %q accepted by Put", id)
		}
		if _, err := v.Get(id); err == nil {
			t.Fatalf("id %q accepted by Get", id)
		}
		if err := v.Delete(id); err == nil {
			t.Fatalf("id %q accepted by Delete", id)
		}
	}
	if err := v.Put("abc", payload(2*chunkSize, 1)); err != nil {
		t.Fatal(err)
	}
	// A backend error on read is an error, not "not found".
	st.failedGet = "vault:abc"
	if _, err := v.Get("abc"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("backend error reported as %v", err)
	}
	st.failedGet = ""
	// Failed chunk deletion is reported and the manifest is kept for a retry.
	st.failDel = true
	if err := v.Delete("abc"); err == nil {
		t.Fatal("delete failure swallowed")
	}
	if _, ok := st.m["vault:abc"]; !ok {
		t.Fatal("manifest removed although chunks remain")
	}
	st.failDel = false
	if err := v.Delete("abc"); err != nil || len(st.m) != 0 {
		t.Fatalf("retry: %v %v", err, st.m)
	}
}

// Every value the vault hands to the store must fit one `security -i` line.
func TestVaultValuesFitMacOSSecurityLine(t *testing.T) {
	st := newMapStore()
	v := New(st)
	id := strings.Repeat("f", 24) // same length as core.VaultKey output
	if err := v.Put(id, payload(maxChunks*chunkSize, 1)); err != nil {
		t.Fatal(err)
	}
	if len(st.m) != maxChunks+1 {
		t.Fatalf("entries=%d", len(st.m))
	}
	for k, val := range st.m {
		if _, err := secret.BuildSecurityAddScript("agy-slot-vault", k, "agy-slot-vault", val); err != nil {
			t.Fatalf("key %s (value %d bytes): %v", k, len(val), err)
		}
	}
	if err := v.Put(id, payload(maxChunks*chunkSize+1, 1)); err == nil {
		t.Fatal("oversized snapshot accepted")
	}
}

func TestVaultOverFileStore(t *testing.T) {
	fs, err := secret.NewFileStore(t.TempDir(), bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	v := New(fs)
	data := payload(3*chunkSize+5, 8)
	if err := v.Put("abc", data); err != nil {
		t.Fatal(err)
	}
	if err := v.Put("abc", data[:100]); err != nil {
		t.Fatal(err)
	}
	got, err := v.Get("abc")
	if err != nil || !bytes.Equal(got, data[:100]) {
		t.Fatalf("%v", err)
	}
	if err := v.Delete("abc"); err != nil {
		t.Fatal(err)
	}
}
