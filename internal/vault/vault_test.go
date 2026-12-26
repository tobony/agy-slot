package vault

import (
	"bytes"
	"strings"
	"testing"

	"github.com/tobony/agy-slot/internal/secret"
)

type mapStore struct{ m map[string]string }

func (s *mapStore) Name() string { return "test" }
func (s *mapStore) Get(k string) (string, bool, error) {
	v, ok := s.m[k]
	return v, ok, nil
}
func (s *mapStore) Set(k, v string) error { s.m[k] = v; return nil }
func (s *mapStore) Delete(k string) error { delete(s.m, k); return nil }

func TestVaultRoundTripAndChecksum(t *testing.T) {
	st := &mapStore{m: map[string]string{}}
	v := New(st)
	data := bytes.Repeat([]byte("0123456789abcdef"), 600) // 9600 bytes, 4 chunks
	if err := v.Put("abc", data); err != nil {
		t.Fatal(err)
	}
	got, err := v.Get("abc")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatal("round trip mismatch")
	}
	chunks := 0
	for k := range st.m {
		if strings.Contains(k, ":chunk:") {
			chunks++
		}
	}
	if chunks != 4 {
		t.Fatalf("expected 4 chunks, got %d", chunks)
	}
	// Tamper with one chunk.
	_ = st.Set("vault:abc:chunk:1", "AAAA")
	if _, err := v.Get("abc"); err == nil {
		t.Fatal("expected checksum error")
	}
	if err := v.Delete("abc"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get("abc"); err == nil {
		t.Fatal("expected missing item error")
	}
}

func TestFileStore(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	fs, err := secret.NewFileStore(t.TempDir(), key)
	if err != nil {
		t.Fatal(err)
	}
	if err := fs.Set("k", "super-secret-value"); err != nil {
		t.Fatal(err)
	}
	got, ok, err := fs.Get("k")
	if err != nil || !ok || got != "super-secret-value" {
		t.Fatalf("got %q ok=%v err=%v", got, ok, err)
	}
	if err := fs.Delete("k"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := fs.Get("k"); ok {
		t.Fatal("expected deleted")
	}
}
