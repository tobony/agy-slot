package app

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tobony/agy-slot/internal/platform"
	"github.com/tobony/agy-slot/internal/store"
)

type fakeInteractive struct {
	calls []platform.Cmd
	token string
	scope string
	code  int
	err   error
}

func (f *fakeInteractive) RunInteractive(_ context.Context, c platform.Cmd) (int, error) {
	f.calls = append(f.calls, c)
	if f.err != nil || f.code != 0 {
		return f.code, f.err
	}
	home := ""
	for _, kv := range c.Env {
		if strings.HasPrefix(kv, "HOME=") {
			home = strings.TrimPrefix(kv, "HOME=")
		}
	}
	if home == "" {
		return 1, nil
	}
	tokDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(tokDir, 0o700); err != nil {
		return 1, err
	}
	if err := os.WriteFile(filepath.Join(tokDir, "antigravity-oauth-token"), []byte(f.token), 0o600); err != nil {
		return 1, err
	}
	if f.scope != "" {
		scopeDir := filepath.Join(home, ".config", "antigravity")
		if err := os.MkdirAll(scopeDir, 0o700); err != nil {
			return 1, err
		}
		if err := os.WriteFile(filepath.Join(scopeDir, "credential-user-scope"), []byte(f.scope), 0o600); err != nil {
			return 1, err
		}
	}
	return 0, nil
}

func TestLoginIsolatedHomeSavesSnapshotWithoutTouchingLive(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	a, live, p := newTestApp(t)
	live.raw = tok("live@example.com")
	inter := &fakeInteractive{token: tok("theangkko@gmail.com"), scope: "scope-1"}
	a.Interactive = inter

	if err := a.Login("theangkko", LoginOptions{NoBrowser: true}); err != nil {
		t.Fatal(err)
	}
	if liveEmail(live) != "live@example.com" || live.writes != 0 {
		t.Fatalf("live login changed: %q writes=%d", liveEmail(live), live.writes)
	}
	if len(inter.calls) != 1 {
		t.Fatalf("calls=%d", len(inter.calls))
	}
	call := inter.calls[0]
	if call.Args[0] != "login" || call.Args[1] != "--no-browser" {
		t.Fatalf("args=%v", call.Args)
	}
	home := ""
	for _, kv := range call.Env {
		if strings.HasPrefix(kv, "HOME=") {
			home = strings.TrimPrefix(kv, "HOME=")
		}
		if strings.HasPrefix(kv, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=") && kv != "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1" {
			t.Fatalf("env=%s", kv)
		}
	}
	if home == "" || home == p.Home {
		t.Fatalf("isolated HOME=%q real=%q", home, p.Home)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("isolated HOME not cleaned up: %v", err)
	}
	m, err := store.LoadMeta(*p)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Accounts["theangkko"]; !ok {
		t.Fatalf("account not saved: %+v", m.Accounts)
	}
	snap, err := a.loadSnapshot("theangkko@gmail.com")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Email != "theangkko@gmail.com" || snap.Token != tok("theangkko@gmail.com") {
		t.Fatalf("snap=%+v", snap)
	}
	b, err := base64.StdEncoding.DecodeString(snap.ScopeB64)
	if err != nil || string(b) != "scope-1" {
		t.Fatalf("scope=%q err=%v", b, err)
	}
}

func TestLoginRejectsAliasConflicts(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	a, live, _ := newTestApp(t)
	live.raw = tok("a@example.com")
	if err := a.SaveAccount("a"); err != nil {
		t.Fatal(err)
	}
	a.Interactive = &fakeInteractive{token: tok("b@example.com")}
	if err := a.Login("a", LoginOptions{}); err == nil {
		t.Fatal("expected alias conflict")
	}
	a.Interactive = &fakeInteractive{token: tok("a@example.com")}
	if err := a.Login("other", LoginOptions{}); err == nil {
		t.Fatal("expected duplicate email conflict")
	}
}

func TestLoginFailureDoesNotSave(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	a, _, p := newTestApp(t)
	a.Interactive = &fakeInteractive{code: 1}
	if err := a.Login("x", LoginOptions{}); err == nil {
		t.Fatal("expected login failure")
	}
	m, _ := store.LoadMeta(*p)
	if len(m.Accounts) != 0 {
		t.Fatalf("account saved on failure: %+v", m.Accounts)
	}
}
