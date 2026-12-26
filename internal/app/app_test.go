package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tobony/agy-slot/internal/core"
	"github.com/tobony/agy-slot/internal/platform"
	"github.com/tobony/agy-slot/internal/secret"
	"github.com/tobony/agy-slot/internal/store"
	"github.com/tobony/agy-slot/internal/vault"
)

func tok(email string) string {
	return `{"id_token_email":"` + email + `","access_token":"x"}`
}

// fakeLive is a scriptable live slot.
type fakeLive struct {
	raw          string
	corruptWrite bool  // next Write stores a different identity
	readErr      error // Read fails
	writeErr     error // every Write fails
	failWrites   int   // the next N Writes fail
	garbleWrite  bool  // next Write stores the right identity, wrong token
	writes       int
	clears       int
}

func (f *fakeLive) Name() string { return "fake-live" }
func (f *fakeLive) Read() (string, bool, error) {
	if f.readErr != nil {
		return "", false, f.readErr
	}
	return f.raw, f.raw != "", nil
}
func (f *fakeLive) Write(raw string) error {
	f.writes++
	if f.writeErr != nil {
		return f.writeErr
	}
	if f.failWrites > 0 {
		f.failWrites--
		return errors.New("injected write failure")
	}
	if f.corruptWrite {
		f.corruptWrite = false
		f.raw = tok("wrong@example.com")
		return nil
	}
	if f.garbleWrite {
		f.garbleWrite = false
		f.raw = `{"id_token_email":"` + core.EmailFromToken(raw) + `","access_token":"garbled"}`
		return nil
	}
	f.raw = raw
	return nil
}
func (f *fakeLive) Clear() error { f.clears++; f.raw = ""; return nil }

type fakeProc struct {
	procs []platform.Proc
	err   error
}

func (f fakeProc) List(context.Context) ([]platform.Proc, error) { return f.procs, f.err }

type fakeRunner struct {
	usage func(platform.Cmd) (string, int)
}

func (f fakeRunner) Run(ctx context.Context, c platform.Cmd) (platform.Result, error) {
	if len(c.Args) > 0 && c.Args[0] == "usage" {
		out, code := "Gemini Models\tWeekly Limit Remaining\t80%\t2026-12-31T10:00:00Z\n", 0
		if f.usage != nil {
			out, code = f.usage(c)
		}
		return platform.Result{Stdout: out, ExitCode: code}, nil
	}
	return platform.Result{}, errors.New("unexpected command")
}

type fakeNotifier struct{ n int }

func (f *fakeNotifier) Notify(title, body string) error { f.n++; return nil }

type fakeSvc struct{}

func (fakeSvc) Kind() string { return "fake" }
func (fakeSvc) Status() (platform.ServiceStatus, error) {
	return platform.ServiceStatus{Name: "fake", Active: false}, nil
}
func (fakeSvc) On(exe string) error { return nil }
func (fakeSvc) Off() error          { return nil }
func (fakeSvc) Restart() error      { return nil }

func newTestApp(t *testing.T) (*App, *fakeLive, *store.Paths) {
	t.Helper()
	home := t.TempDir()
	p := store.Paths{
		Home:         home,
		DataDir:      filepath.Join(home, ".local", "share", "agy-slot"),
		AgyPath:      filepath.Join(home, "agy"),
		AppPath:      filepath.Join(home, "Antigravity"),
		ScopeFile:    filepath.Join(home, "scope"),
		TokenFile:    filepath.Join(home, "token"),
		TokenUnified: filepath.Join(home, "token-unified"),
		GuardMarker:  filepath.Join(home, "marker"),
	}
	live := &fakeLive{}
	st := secret.NewMemStore()
	a := NewWithDeps(p, live, vault.New(st), st, fakeProc{}, fakeRunner{}, &fakeNotifier{}, fakeSvc{})
	a.Out = &bytes.Buffer{}
	a.Err = &bytes.Buffer{}
	a.Clock = func() time.Time { return time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC) }
	if err := p.EnsureDataDir(); err != nil {
		t.Fatal(err)
	}
	return a, live, &p
}

func TestSaveUseAndRollback(t *testing.T) {
	a, live, _ := newTestApp(t)
	live.raw = tok("a@example.com")
	if err := a.SaveAccount("a"); err != nil {
		t.Fatal(err)
	}
	live.raw = tok("b@example.com")
	if err := a.SaveAccount("b"); err != nil {
		t.Fatal(err)
	}
	if err := a.Use("a", UseOptions{}); err != nil {
		t.Fatal(err)
	}
	if core.EmailFromToken(live.raw) != "a@example.com" {
		t.Fatalf("live=%s", live.raw)
	}
	// Verification failure must roll back to the previous live slot.
	live.corruptWrite = true
	if err := a.Use("b", UseOptions{}); err == nil {
		t.Fatal("expected verification failure")
	}
	if core.EmailFromToken(live.raw) != "a@example.com" {
		t.Fatalf("rollback failed: %s", live.raw)
	}
}

func TestDuplicateEmailRejected(t *testing.T) {
	a, live, _ := newTestApp(t)
	live.raw = tok("a@example.com")
	if err := a.SaveAccount("a"); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveAccount("other"); err == nil {
		t.Fatal("expected duplicate email error")
	}
}

func TestWatchOnceAutoSwitch(t *testing.T) {
	a, live, p := newTestApp(t)
	live.raw = tok("a@example.com")
	if err := a.SaveAccount("a"); err != nil {
		t.Fatal(err)
	}
	live.raw = tok("b@example.com")
	if err := a.SaveAccount("b"); err != nil {
		t.Fatal(err)
	}
	live.raw = tok("a@example.com")
	s, _ := store.LoadSettings(*p)
	s.AutoSwitch = true
	s.ThresholdPct = 50
	if err := store.SaveSettings(*p, s); err != nil {
		t.Fatal(err)
	}
	a.Runner = fakeRunner{usage: func(c platform.Cmd) (string, int) {
		return "Gemini Models\tWeekly Limit Remaining\t0%\t2026-12-26T13:00:00Z\n", 0
	}}
	if err := a.WatchOnce(context.Background(), WatchOptions{}); err != nil {
		t.Fatal(err)
	}
	if core.EmailFromToken(live.raw) != "b@example.com" {
		t.Fatalf("expected switch to b, got %s", live.raw)
	}
}

func TestGuardMarkerRemoved(t *testing.T) {
	a, live, p := newTestApp(t)
	live.raw = tok("a@example.com")
	if err := a.SaveAccount("a"); err != nil {
		t.Fatal(err)
	}
	s, _ := store.LoadSettings(*p)
	s.Guard = true
	if err := store.SaveSettings(*p, s); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.GuardMarker, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.WatchOnce(context.Background(), WatchOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.GuardMarker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker still exists: %v", err)
	}
}
