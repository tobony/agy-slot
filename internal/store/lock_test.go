package store

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tobony/agy-slot/internal/core"
)

func shortLockTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	old := LockTimeout
	LockTimeout = d
	t.Cleanup(func() { LockTimeout = old })
}

func TestLockIsExclusiveAndTimesOut(t *testing.T) {
	p := testPaths(t)
	shortLockTimeout(t, 300*time.Millisecond)
	l1, err := p.AcquireLock()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := p.AcquireLock(); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("second acquire: %v", err)
	}
	if time.Since(start) < 250*time.Millisecond {
		t.Fatal("did not wait for the timeout")
	}
	if err := l1.Release(); err != nil {
		t.Fatal(err)
	}
	if err := l1.Release(); err != nil {
		t.Fatalf("double release: %v", err)
	}
	var nilLock *Lock
	if err := nilLock.Release(); err != nil {
		t.Fatalf("nil release: %v", err)
	}
	l2, err := p.AcquireLock()
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	_ = l2.Release()
}

func TestLockWaitsForRelease(t *testing.T) {
	p := testPaths(t)
	l1, err := p.AcquireLock()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = l1.Release()
	}()
	l2, err := p.AcquireLock()
	if err != nil {
		t.Fatalf("waiter: %v", err)
	}
	_ = l2.Release()
}

// A lock file left on disk by a dead process (the failure mode of the old
// O_EXCL Windows lock) must not block anyone.
func TestStaleLockFileDoesNotBlock(t *testing.T) {
	p := testPaths(t)
	if err := p.EnsureDataDir(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.LockPath(), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	shortLockTimeout(t, time.Second)
	l, err := p.AcquireLock()
	if err != nil {
		t.Fatalf("stale lock file blocked acquisition: %v", err)
	}
	_ = l.Release()
}

func TestLockSerializesReadModifyWrite(t *testing.T) {
	p := testPaths(t)
	const workers, rounds = 8, 25
	var inside int32
	var wg sync.WaitGroup
	errs := make(chan error, workers*rounds)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				l, err := p.AcquireLock()
				if err != nil {
					errs <- err
					return
				}
				if atomic.AddInt32(&inside, 1) != 1 {
					errs <- errors.New("two holders inside the critical section")
				}
				s, err := LoadSettings(p)
				if err != nil {
					errs <- err
				}
				s.GuardianMinutes++
				if err := SaveSettings(p, s); err != nil {
					errs <- err
				}
				atomic.AddInt32(&inside, -1)
				_ = l.Release()
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	s, err := LoadSettings(p)
	if err != nil {
		t.Fatal(err)
	}
	if want := core.DefaultSettings().GuardianMinutes + workers*rounds; s.GuardianMinutes != want {
		t.Fatalf("lost updates: got %d want %d", s.GuardianMinutes, want)
	}
}

func TestLockPathMustBeRegularFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix-only")
	}
	p := testPaths(t)
	if err := p.EnsureDataDir(); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(p.Home, "elsewhere"), p.LockPath()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.AcquireLock(); err == nil {
		t.Fatal("symlinked lock path accepted")
	}
	if _, err := os.Stat(filepath.Join(p.Home, "elsewhere")); err == nil {
		t.Fatal("lock creation followed the symlink")
	}
}

func TestEnsureDataDir(t *testing.T) {
	if err := (Paths{DataDir: "relative/dir"}).EnsureDataDir(); err == nil {
		t.Fatal("relative data dir accepted")
	}
	if err := (Paths{}).EnsureDataDir(); err == nil {
		t.Fatal("empty data dir accepted")
	}
	p := testPaths(t)
	if err := os.MkdirAll(p.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := p.EnsureDataDir(); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(p.DataDir)
		if st.Mode().Perm() != 0o700 {
			t.Fatalf("mode %o", st.Mode().Perm())
		}
	}
	file := filepath.Join(p.Home, "file")
	_ = os.WriteFile(file, nil, 0o600)
	if err := (Paths{DataDir: file}).EnsureDataDir(); err == nil {
		t.Fatal("file accepted as data dir")
	}
}

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "f.json")
	if err := WriteFileAtomic(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(path, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if string(b) != "two" {
		t.Fatalf("%q", b)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("temp files left: %v", entries)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(path)
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("mode %o", st.Mode().Perm())
		}
		// Replacing a symlink must not write through it.
		target := filepath.Join(dir, "target")
		_ = os.WriteFile(target, []byte("keep"), 0o600)
		link := filepath.Join(dir, "link")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if err := WriteFileAtomic(link, []byte("new"), 0o600); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(target); string(b) != "keep" {
			t.Fatal("atomic write followed a symlink")
		}
	}
}

func TestLoadersRejectCorruptJSONAndTolerateMissing(t *testing.T) {
	p := testPaths(t)
	if m, err := LoadMeta(p); err != nil || len(m.Accounts) != 0 {
		t.Fatalf("missing meta: %v", err)
	}
	if s, err := LoadSettings(p); err != nil || s.AutoSwitch {
		t.Fatalf("missing settings: %+v %v", s, err)
	}
	if h, err := LoadHold(p); err != nil || h != nil {
		t.Fatalf("missing hold: %v %v", h, err)
	}
	_ = p.EnsureDataDir()
	for _, f := range []string{p.AccountsPath(), p.SettingsPath(), p.StatePath(), p.HoldPath()} {
		if err := os.WriteFile(f, []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := LoadMeta(p); err == nil {
		t.Fatal("corrupt accounts.json accepted")
	}
	if _, err := LoadSettings(p); err == nil {
		t.Fatal("corrupt config.json accepted")
	}
	if _, err := LoadState(p); err == nil {
		t.Fatal("corrupt watch_state.json accepted")
	}
	if _, err := LoadHold(p); err == nil {
		t.Fatal("corrupt hold.json accepted")
	}
	// Out-of-range settings on disk are normalised on load.
	_ = os.WriteFile(p.SettingsPath(), []byte(`{"auto_switch":true,"threshold_pct":1000,"max_switches_per_hour":-4}`), 0o600)
	s, err := LoadSettings(p)
	if err != nil || s.ThresholdPct != 99 || s.MaxSwitchesPerHour != 2 {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestAuditTailAndTornLines(t *testing.T) {
	p := testPaths(t)
	for i := 0; i < 5; i++ {
		if err := AppendAudit(p, core.AuditEvent{Action: "switch", Result: "ok", Reason: strings.Repeat("x", i)}); err != nil {
			t.Fatal(err)
		}
	}
	f, _ := os.OpenFile(p.AuditPath(), os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString("{\"action\":\"torn\n\n")
	_ = f.Close()
	evs, err := ReadAudit(p, 3)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Action != "switch" {
			t.Fatalf("torn line surfaced: %+v", ev)
		}
	}
	all, _ := ReadAudit(p, 0)
	if len(all) != 5 {
		t.Fatalf("got %d events", len(all))
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(p.AuditPath())
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("audit mode %o", st.Mode().Perm())
		}
	}
	// Tail reads drop the first partial line.
	big := filepath.Join(p.Home, "big")
	_ = os.WriteFile(big, []byte("aaaaaaaa\nbbbb\ncccc\n"), 0o600)
	b, err := readTail(big, 12)
	if err != nil || string(b) != "bbbb\ncccc\n" {
		t.Fatalf("%q %v", b, err)
	}
}
