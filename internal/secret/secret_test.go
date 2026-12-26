package secret

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestBuildSecurityAddScript(t *testing.T) {
	line, err := BuildSecurityAddScript("gemini", "antigravity-unified", "gemini", "go-keyring-base64:QUJD+/=")
	if err != nil {
		t.Fatal(err)
	}
	want := "add-generic-password -U -s gemini -a antigravity-unified -l gemini -w go-keyring-base64:QUJD+/=\n"
	if line != want {
		t.Fatalf("got %q", line)
	}
	if strings.Count(line, "\n") != 1 {
		t.Fatal("script must be exactly one line")
	}
}

func TestBuildSecurityAddScriptRejectsUnsafe(t *testing.T) {
	const marker = "SUPERSECRET"
	bad := []string{
		"",
		marker + "\ndelete-generic-password -s gemini",
		marker + "\r",
		marker + " with space",
		marker + "'quote",
		marker + `"dquote`,
		marker + `\backslash`,
		marker + "\x00",
		marker + "\t",
		marker + "$(x)",
		marker + ";",
		"-" + marker,
		marker + "é",
	}
	for _, v := range bad {
		line, err := BuildSecurityAddScript("gemini", "antigravity", "gemini", v)
		if err == nil {
			t.Fatalf("value %q accepted: %q", v, line)
		}
		if strings.Contains(err.Error(), marker) {
			t.Fatalf("error leaks the value: %v", err)
		}
	}
	for _, f := range []string{"a b", "a\nb", "", "-U", "a'b"} {
		if _, err := BuildSecurityAddScript(f, "acct", "label", "v"); err == nil {
			t.Fatalf("service %q accepted", f)
		}
		if _, err := BuildSecurityAddScript("svc", f, "label", "v"); err == nil {
			t.Fatalf("account %q accepted", f)
		}
		if _, err := BuildSecurityAddScript("svc", "acct", f, "v"); err == nil {
			t.Fatalf("label %q accepted", f)
		}
	}
}

func TestBuildSecurityAddScriptLineLimit(t *testing.T) {
	prefix := len("add-generic-password -U -s s -a a -l l -w \n")
	fits := strings.Repeat("A", MaxSecurityLine-prefix)
	line, err := BuildSecurityAddScript("s", "a", "l", fits)
	if err != nil || len(line) != MaxSecurityLine {
		t.Fatalf("len=%d err=%v", len(line), err)
	}
	_, err = BuildSecurityAddScript("s", "a", "l", fits+"A")
	if !errors.Is(err, ErrSecurityValueTooLarge) {
		t.Fatalf("expected too-large error, got %v", err)
	}
	if MaxSecurityLine >= 4096 {
		t.Fatal("limit must stay below the security(1) line buffer")
	}
}

func TestClassifySecretToolExit(t *testing.T) {
	if nf, err := ClassifySecretToolExit(1, ""); !nf || err != nil {
		t.Fatalf("silent exit 1 is not-found: %v %v", nf, err)
	}
	if nf, err := ClassifySecretToolExit(1, "  \n"); !nf || err != nil {
		t.Fatalf("whitespace stderr is not-found: %v %v", nf, err)
	}
	for _, msg := range []string{
		"secret-tool: Cannot autolaunch D-Bus without X11 $DISPLAY",
		"secret-tool: The name org.freedesktop.secrets was not provided by any .service files",
		"secret-tool: Error calling StartServiceByName",
	} {
		nf, err := ClassifySecretToolExit(1, msg+"\nsecond line")
		if nf || err == nil {
			t.Fatalf("%q: nf=%v err=%v", msg, nf, err)
		}
		if strings.Contains(err.Error(), "second line") {
			t.Fatal("only the first stderr line belongs in the error")
		}
	}
	if nf, err := ClassifySecretToolExit(2, ""); nf || err == nil {
		t.Fatal("other exit codes are errors")
	}
}

func newFS(t *testing.T, keyByte byte) (*FileStore, string) {
	t.Helper()
	dir := t.TempDir()
	fs, err := NewFileStore(dir, bytes.Repeat([]byte{keyByte}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return fs, dir
}

func TestFileStoreEncryptsAndBindsKey(t *testing.T) {
	fs, dir := newFS(t, 7)
	const secret = "plaintext-token-value-0123456789"
	if err := fs.Set("k1", secret); err != nil {
		t.Fatal(err)
	}
	if err := fs.Set("k2", "other"); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("leftover temp files: %v", entries)
	}
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		if bytes.Contains(b, []byte(secret)) || bytes.Contains(b, []byte("k1")) {
			t.Fatal("plaintext or key name on disk")
		}
		if runtime.GOOS != "windows" {
			st, _ := os.Stat(filepath.Join(dir, e.Name()))
			if st.Mode().Perm() != 0o600 {
				t.Fatalf("mode %o", st.Mode().Perm())
			}
		}
	}
	// Copy k1's ciphertext over k2: must not decrypt as k2.
	b, _ := os.ReadFile(fs.path("k1"))
	if err := os.WriteFile(fs.path("k2"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if v, ok, err := fs.Get("k2"); err == nil {
		t.Fatalf("swapped ciphertext accepted: %q ok=%v", v, ok)
	}
	if v, ok, err := fs.Get("k1"); err != nil || !ok || v != secret {
		t.Fatalf("k1: %q %v %v", v, ok, err)
	}
	// Bit flip.
	b[len(b)-1] ^= 1
	_ = os.WriteFile(fs.path("k1"), b, 0o600)
	if _, _, err := fs.Get("k1"); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
	// Truncated.
	_ = os.WriteFile(fs.path("k1"), []byte{1, 2, 3}, 0o600)
	if _, _, err := fs.Get("k1"); err == nil {
		t.Fatal("truncated value accepted")
	}
	// Missing.
	if _, ok, err := fs.Get("nope"); ok || err != nil {
		t.Fatalf("missing: ok=%v err=%v", ok, err)
	}
	if err := fs.Delete("nope"); err != nil {
		t.Fatal(err)
	}
}

func TestFileStoreWrongMasterKey(t *testing.T) {
	fs, dir := newFS(t, 1)
	if err := fs.Set("k", "v"); err != nil {
		t.Fatal(err)
	}
	other, err := NewFileStore(dir, bytes.Repeat([]byte{2}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := other.Get("k"); err == nil {
		t.Fatal("wrong key decrypted")
	}
	if _, err := NewFileStore(dir, []byte("short")); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestFileStoreReadsLegacyFormat(t *testing.T) {
	fs, _ := newFS(t, 9)
	// The first 0.1 builds wrote nonce||ciphertext with no AAD and no magic.
	nonce := bytes.Repeat([]byte{3}, fs.gcm.NonceSize())
	legacy := fs.gcm.Seal(append([]byte{}, nonce...), nonce, []byte("old-value"), nil)
	if err := os.WriteFile(fs.path("k"), legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	v, ok, err := fs.Get("k")
	if err != nil || !ok || v != "old-value" {
		t.Fatalf("legacy read: %q %v %v", v, ok, err)
	}
	// Rewriting upgrades it to the bound format.
	if err := fs.Set("k", v); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(fs.path("k"))
	if !bytes.HasPrefix(b, fileMagic) {
		t.Fatal("rewrite did not upgrade format")
	}
}

func TestMasterKeyLifecycle(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "master.key")
	k1, err := LoadOrCreateMasterKey(path)
	if err != nil || len(k1) != 32 {
		t.Fatalf("%d %v", len(k1), err)
	}
	if bytes.Equal(k1, make([]byte, 32)) {
		t.Fatal("key is all zero")
	}
	k2, err := LoadOrCreateMasterKey(path)
	if err != nil || !bytes.Equal(k1, k2) {
		t.Fatal("key changed on reload")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temp files left behind: %v", entries)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(path)
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("mode %o", st.Mode().Perm())
		}
		// Loosened permissions are repaired on load.
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOrCreateMasterKey(path); err != nil {
			t.Fatal(err)
		}
		st, _ = os.Stat(path)
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("mode not repaired: %o", st.Mode().Perm())
		}
	}
}

func TestMasterKeyDamagedIsNotReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "master.key")
	for _, content := range [][]byte{{}, []byte("short"), bytes.Repeat([]byte{1}, 33)} {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOrCreateMasterKey(path); err == nil {
			t.Fatalf("damaged key (%d bytes) accepted", len(content))
		}
		got, _ := os.ReadFile(path)
		if !bytes.Equal(got, content) {
			t.Fatal("damaged key file was overwritten")
		}
	}
}

func TestMasterKeySymlinkRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(target, bytes.Repeat([]byte{5}, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "master.key")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateMasterKey(path); err == nil {
		t.Fatal("symlinked master key accepted")
	}
}

func TestMasterKeyConcurrentCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "master.key")
	const n = 16
	keys := make([][]byte, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			keys[i], errs[i] = LoadOrCreateMasterKey(path)
		}(i)
	}
	wg.Wait()
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("creator %d: %v", i, errs[i])
		}
		if !bytes.Equal(keys[i], onDisk) {
			t.Fatalf("creator %d holds a key that is not the one on disk", i)
		}
	}
}

func TestMemStoreConcurrent(t *testing.T) {
	m := NewMemStore()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_ = m.Set("k", "v")
				_, _, _ = m.Get("k")
				_ = m.Delete("k")
			}
		}()
	}
	wg.Wait()
}
