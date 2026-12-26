package app

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/tobony/agy-slot/internal/core"
	"github.com/tobony/agy-slot/internal/platform"
	"github.com/tobony/agy-slot/internal/store"
)

type UseOptions struct {
	RestartApp    bool
	DryRun        bool
	StartGuardian bool
}

func (a *App) applyScope(scopeB64 string) error {
	if scopeB64 == "" {
		if err := os.Remove(a.Paths.ScopeFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := base64.StdEncoding.DecodeString(scopeB64)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(a.Paths.ScopeFile), 0o700); err != nil {
		return err
	}
	return store.WriteFileAtomic(a.Paths.ScopeFile, b, 0o600)
}

func (a *App) restoreLive(raw string, existed bool) {
	if existed {
		_ = a.Live.Write(raw)
	} else {
		_ = a.Live.Clear()
	}
}

func (a *App) restoreScope(scope []byte) {
	if scope == nil {
		_ = os.Remove(a.Paths.ScopeFile)
		return
	}
	_ = os.MkdirAll(filepath.Dir(a.Paths.ScopeFile), 0o700)
	_ = store.WriteFileAtomic(a.Paths.ScopeFile, scope, 0o600)
}

func (a *App) stopProcesses(pids []int, timeout time.Duration) []int {
	for _, pid := range pids {
		_ = platform.Terminate(pid)
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var alive []int
		for _, pid := range pids {
			if platform.PIDAlive(pid) {
				alive = append(alive, pid)
			}
		}
		if len(alive) == 0 {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	var alive []int
	for _, pid := range pids {
		if platform.PIDAlive(pid) {
			alive = append(alive, pid)
		}
	}
	return alive
}

func (a *App) relaunchApp() {
	if runtime.GOOS == "darwin" {
		_ = platform.SpawnDetached("open", []string{"-a", a.Paths.AppPath}, "")
		return
	}
	_ = platform.SpawnDetached(a.Paths.AppPath, nil, "")
}

func (a *App) StartGuardian(name string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	_ = platform.SpawnDetached(exe, []string{"_follow", name}, a.Paths.FollowLogPath())
}

func (a *App) Use(name string, opts UseOptions) error {
	m, err := store.LoadMeta(a.Paths)
	if err != nil {
		return err
	}
	acc := m.Accounts[name]
	if acc == nil {
		return fmt.Errorf("%w: %s", core.ErrAccountNotFound, name)
	}
	if acc.ExpiredAt != "" {
		return fmt.Errorf("%w: %s (run agy-slot login %s)", core.ErrExpired, name, name)
	}
	targetEmail := core.NormalizeEmail(acc.Email)
	snap, err := a.loadSnapshot(targetEmail)
	if err != nil {
		return err
	}
	if snap.Email == "" {
		snap.Email = targetEmail
	}
	if core.NormalizeEmail(snap.Email) != targetEmail {
		return fmt.Errorf("snapshot identity mismatch for %s", name)
	}
	if snap.Token == "" {
		return fmt.Errorf("snapshot token is empty for %s", name)
	}

	curName := a.currentName(m)
	curEmail, curRaw, curErr := a.currentEmail()
	curPresent := curErr == nil && curRaw != ""
	if curName == name && curPresent {
		a.out("already on %s", name)
		return nil
	}

	procs, _ := a.Proc.List(context.Background())
	apps, agys := platform.AntigravityProcesses(procs, a.Paths.AgyPath, a.Paths.AppPath)
	var appPIDs, agyPIDs []int
	for _, p := range apps {
		appPIDs = append(appPIDs, p.PID)
	}
	for _, p := range agys {
		agyPIDs = append(agyPIDs, p.PID)
	}

	a.out("switch: %s → %s (%s)", displayName(curName, curEmail), name, targetEmail)
	for _, p := range apps {
		a.out("  desktop app: pid %d will be restarted", p.PID)
	}
	for _, p := range agys {
		a.out("  running agy: pid %d will keep its old account (reopen with agy -c)", p.PID)
	}
	if opts.DryRun {
		a.out("dry-run: no changes made")
		return nil
	}
	if len(apps) > 0 && !opts.RestartApp {
		return fmt.Errorf("desktop app is running (pid %v); pass --restart-app or close it first", appPIDs)
	}

	lock, err := a.Lock()
	if err != nil {
		return err
	}
	defer lock.Release()

	// Re-read inside the lock.
	prevSlice, prevOK, _ := a.Live.Read()
	prevEmail := core.EmailFromToken(prevSlice)
	prevMeta, err := store.LoadMeta(a.Paths)
	if err != nil {
		return err
	}
	prevName := a.currentName(prevMeta)

	if prevName != "" && prevOK {
		if s, err := a.snapshotLive(prevEmail, prevSlice); err == nil {
			_ = a.storeSnapshot(s)
		}
	}

	if len(apps) > 0 {
		left := a.stopProcesses(appPIDs, 12*time.Second)
		if len(left) > 0 {
			a.audit("switch", name, "fail", fmt.Sprintf("desktop app did not exit: %v", left), left)
			return fmt.Errorf("desktop app did not exit: %v", left)
		}
	}

	if err := a.Live.Write(snap.Token); err != nil {
		a.audit("switch", name, "fail", "live slot write: "+err.Error(), nil)
		return err
	}
	rb, ok, err := a.Live.Read()
	if err != nil || !ok {
		a.restoreLive(prevSlice, prevOK)
		a.audit("switch", name, "fail", "readback failed", nil)
		return fmt.Errorf("readback failed after switch")
	}
	rbEmail := core.NormalizeEmail(core.EmailFromToken(rb))
	fpOK := snap.Fingerprint == "" || core.TokenFingerprint(rb) == snap.Fingerprint
	if rbEmail != targetEmail || !fpOK {
		a.restoreLive(prevSlice, prevOK)
		a.audit("switch", name, "fail", "identity verification failed; rolled back", nil)
		return fmt.Errorf("identity verification failed (got %q), rolled back", rbEmail)
	}

	prevScope, _ := a.readScope()
	if err := a.applyScope(snap.ScopeB64); err != nil {
		a.restoreLive(prevSlice, prevOK)
		a.restoreScope(prevScope)
		a.audit("switch", name, "fail", "scope file: "+err.Error(), nil)
		return err
	}

	now := a.now().UTC().Format(time.RFC3339)
	acc.LastUsedAt = now
	acc.UpdatedAt = now
	m.LastSwitch = &core.LastSwitch{
		Account:    name,
		At:         now,
		OldAgyPIDs: agyPIDs,
		OldAppPIDs: appPIDs,
	}
	if err := store.SaveMeta(a.Paths, m); err != nil {
		a.restoreLive(prevSlice, prevOK)
		a.restoreScope(prevScope)
		return err
	}
	a.audit("switch", name, "ok", fmt.Sprintf("from %s", displayName(prevName, prevEmail)), agyPIDs)
	a.out("switched to %s (%s)", name, targetEmail)

	if opts.RestartApp && len(apps) > 0 {
		a.relaunchApp()
	}
	if opts.StartGuardian && len(agyPIDs) > 0 {
		m.LastSwitch.GuardianRun = true
		_ = store.SaveMeta(a.Paths, m)
		a.StartGuardian(name)
		a.out("guardian started (bounded to old agy processes)")
	}
	return nil
}

func displayName(name, email string) string {
	if name != "" {
		return name
	}
	if email != "" {
		return email
	}
	return "(unsaved)"
}

func (a *App) GuardianCheck(name string) (bool, error) {
	m, err := store.LoadMeta(a.Paths)
	if err != nil {
		return false, err
	}
	acc := m.Accounts[name]
	if acc == nil {
		return false, core.ErrAccountNotFound
	}
	if m.LastSwitch == nil || m.LastSwitch.Account != name {
		return false, nil
	}
	var alive []int
	for _, pid := range m.LastSwitch.OldAgyPIDs {
		if platform.PIDAlive(pid) {
			alive = append(alive, pid)
		}
	}
	if len(alive) == 0 {
		return false, nil
	}
	email, raw, err := a.currentEmail()
	if err != nil {
		// User cleared or no login: never recreate it.
		return false, nil
	}
	if core.NormalizeEmail(email) == core.NormalizeEmail(acc.Email) {
		return true, nil
	}
	snap, err := a.loadSnapshot(acc.Email)
	if err != nil {
		return false, err
	}
	lock, err := a.Lock()
	if err != nil {
		return false, err
	}
	defer lock.Release()
	if err := a.Live.Write(snap.Token); err != nil {
		return false, err
	}
	rb, ok, _ := a.Live.Read()
	if !ok || core.NormalizeEmail(core.EmailFromToken(rb)) != core.NormalizeEmail(acc.Email) {
		_ = a.Live.Write(raw)
		return false, nil
	}
	a.audit("guardian_reapply", name, "ok", "old agy process overwrote live slot", alive)
	return true, nil
}

func (a *App) Follow(name string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 120 * time.Minute
	}
	deadline := time.Now().Add(timeout)
	for {
		if time.Now().After(deadline) {
			return nil
		}
		keep, err := a.GuardianCheck(name)
		if err != nil {
			return err
		}
		if !keep {
			return nil
		}
		time.Sleep(15 * time.Second)
	}
}

func summarizeScope() string {
	if runtime.GOOS == "darwin" {
		return strings.TrimSpace("macOS Keychain")
	}
	return strings.TrimSpace("Linux Secret Service")
}
