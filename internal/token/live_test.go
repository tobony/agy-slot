package token

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/tobony/agy-slot/internal/store"
)

func paths(t *testing.T) store.Paths {
	t.Helper()
	dir := filepath.Join(t.TempDir(), ".gemini", "antigravity-cli")
	base := filepath.Join(dir, "antigravity-oauth-token")
	return store.Paths{TokenFile: base, TokenUnified: base + "-unified"}
}

func TestFileLive(t *testing.T) {
	p := paths(t)
	l := NewFileLive(p)
	if v, ok, err := l.Read(); v != "" || ok || err != nil {
		t.Fatalf("empty slot: %q %v %v", v, ok, err)
	}
	if err := l.Clear(); err != nil {
		t.Fatalf("clear on empty: %v", err)
	}
	if err := l.Write(""); err == nil {
		t.Fatal("empty token written")
	}
	if err := l.Write("tok-base"); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(p.TokenFile)
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("token file mode: %v %v", st, err)
		}
		dst, _ := os.Stat(filepath.Dir(p.TokenFile))
		if dst.Mode().Perm() != 0o700 {
			t.Fatalf("token dir mode %o", dst.Mode().Perm())
		}
	}
	if v, ok, _ := l.Read(); !ok || v != "tok-base" {
		t.Fatalf("%q", v)
	}
	// Once the unified file exists it is both preferred and written.
	if err := os.WriteFile(p.TokenUnified, []byte("  tok-unified\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := l.Read(); v != "tok-unified" {
		t.Fatalf("unified not preferred: %q", v)
	}
	if err := l.Write("tok-new"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p.TokenUnified); string(b) != "tok-new" {
		t.Fatalf("write did not target the unified file: %q", b)
	}
	// A whitespace-only file is not a login.
	_ = os.WriteFile(p.TokenUnified, []byte(" \n"), 0o600)
	if v, _, _ := l.Read(); v != "tok-base" {
		t.Fatalf("fallback to base: %q", v)
	}
	if err := l.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := l.Read(); ok {
		t.Fatal("clear left a token")
	}
}

func TestFileLiveReadErrorIsNotAbsence(t *testing.T) {
	p := paths(t)
	// A directory where the token file should be: read fails with an error
	// that is not "does not exist".
	if err := os.MkdirAll(p.TokenUnified, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := NewFileLive(p).Read(); err == nil || ok {
		t.Fatalf("read error reported as ok=%v err=%v", ok, err)
	}
}

func TestBackendModeSelection(t *testing.T) {
	p := paths(t)
	for _, m := range []string{"", "auto", "AUTO", "file", "keyring", "Keyring"} {
		if !ValidMode(m) {
			t.Errorf("%q should be valid", m)
		}
	}
	for _, m := range []string{"keyrnig", "plain", "none", "file "} {
		if ValidMode(m) {
			t.Errorf("%q should be invalid", m)
		}
		if _, err := New(p, m, true); err == nil {
			t.Errorf("New accepted mode %q", m)
		}
	}
	l, err := New(p, "file", true)
	if err != nil || l.Name() != "file-token" {
		t.Fatalf("file mode: %v %v", l, err)
	}
	// auto never pairs a file vault with a keyring live slot.
	l, err = New(p, "auto", false)
	if err != nil || l.Name() != "file-token" {
		t.Fatalf("auto without keyring vault: %v %v", l, err)
	}
}
