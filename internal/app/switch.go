package app

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/tobony/agy-slot/internal/core"
	"github.com/tobony/agy-slot/internal/platform"
	"github.com/tobony/agy-slot/internal/store"
)

type UseOptions struct {
	RestartApp    bool
	DryRun        bool
	StartGuardian bool
	// ReloadRuntime restarts an idle agy server and reloads idle Paseo
	// antigravity agents so they pick up the new credential while keeping
	// their conversations.
	ReloadRuntime bool
	// DiscardCurrent allows switching away from a live login that has no
	// saved snapshot (it cannot be restored afterwards).
	DiscardCurrent bool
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
		return errors.New("snapshot scope data is not valid base64")
	}
	return a.writeScope(b)
}

func (a *App) writeScope(b []byte) error {
	if err := os.MkdirAll(filepath.Dir(a.Paths.ScopeFile), 0o700); err != nil {
		return err
	}
	return store.WriteFileAtomic(a.Paths.ScopeFile, b, 0o600)
}

// restoreLive puts the live slot back to its pre-switch value and confirms it
// by reading it back. It retries once: this is the last line of defence
// against leaving the user logged in as the wrong account.
func (a *App) restoreLive(raw string, existed bool) error {
	var last error
	for attempt := 0; attempt < 2; attempt++ {
		if existed {
			if err := a.Live.Write(raw); err != nil {
				last = err
				continue
			}
			rb, ok, err := a.Live.Read()
			if err != nil {
				last = err
				continue
			}
			if !ok || !core.SameToken(rb, raw) {
				last = errors.New("live slot does not hold the previous token after restore")
				continue
			}
			return nil
		}
		if err := a.Live.Clear(); err != nil {
			last = err
			continue
		}
		if _, ok, err := a.Live.Read(); err != nil {
			last = err
			continue
		} else if ok {
			last = errors.New("live slot is still populated after clear")
			continue
		}
		return nil
	}
	return last
}

func (a *App) restoreScope(scope []byte) error {
	if scope == nil {
		if err := os.Remove(a.Paths.ScopeFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return a.writeScope(scope)
}

func (a *App) stopProcesses(pids []int, timeout time.Duration) []int {
	for _, pid := range pids {
		_ = platform.Terminate(pid)
	}
	deadline := time.Now().Add(timeout)
	for {
		var alive []int
		for _, pid := range pids {
			if platform.PIDAlive(pid) {
				alive = append(alive, pid)
			}
		}
		if len(alive) == 0 || !time.Now().Before(deadline) {
			return alive
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func (a *App) relaunchApp() {
	if a.Paths.AppPath == "" {
		return
	}
	if runtime.GOOS == "darwin" {
		_ = platform.SpawnDetached("/usr/bin/open", []string{"-a", a.Paths.AppPath}, "")
		return
	}
	_ = platform.SpawnDetached(a.Paths.AppPath, nil, "")
}

func (a *App) StartGuardian(name string) error {
	if a.SpawnGuardian != nil {
		return a.SpawnGuardian(name)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// "--" keeps the alias from ever being parsed as a flag.
	return platform.SpawnDetached(exe, []string{"_follow", "--", name}, a.Paths.FollowLogPath())
}

// switchPlan is everything a switch needs to know before it changes anything.
type switchPlan struct {
	meta        *core.Meta
	acc         *core.Account
	targetEmail string
	snap        core.Snapshot
	prevRaw     string
	prevOK      bool
	prevEmail   string
	prevName    string
	apps, agys  []platform.Proc
	procErr     error
	already     bool
}

func pids(procs []platform.Proc) []int {
	var out []int
	for _, p := range procs {
		out = append(out, p.PID)
	}
	return out
}

// planSwitch validates the request and gathers the current state. It never
// mutates anything, so it backs --dry-run directly; a real switch calls it
// again under the state lock.
func (a *App) planSwitch(name string) (*switchPlan, error) {
	m, err := store.LoadMeta(a.Paths)
	if err != nil {
		return nil, err
	}
	acc := m.Accounts[name]
	if acc == nil {
		return nil, fmt.Errorf("%w: %s", core.ErrAccountNotFound, name)
	}
	if acc.ExpiredAt != "" {
		return nil, fmt.Errorf("%w: %s (log in to that account with agy, then run: agy-slot save %s)", core.ErrExpired, name, name)
	}
	p := &switchPlan{meta: m, acc: acc, targetEmail: core.NormalizeEmail(acc.Email)}
	if p.targetEmail == "" {
		return nil, fmt.Errorf("account %s has no email in accounts.json", name)
	}
	if p.snap, err = a.loadSnapshot(p.targetEmail); err != nil {
		return nil, err
	}
	if p.snap.Token == "" {
		return nil, fmt.Errorf("snapshot token is empty for %s", name)
	}
	// Check the identity inside the token itself, not just the snapshot's
	// label, before the live slot is touched at all.
	if core.NormalizeEmail(p.snap.Email) != p.targetEmail || core.EmailFromToken(p.snap.Token) != p.targetEmail {
		return nil, fmt.Errorf("snapshot identity mismatch for %s: the stored token does not belong to %s", name, p.targetEmail)
	}

	// A read error is not "no login": acting on that would let a later
	// rollback clear a login that is actually present.
	p.prevRaw, p.prevOK, err = a.Live.Read()
	if err != nil {
		return nil, fmt.Errorf("cannot read the current login from %s: %w", a.Live.Name(), err)
	}
	if p.prevOK {
		p.prevEmail = core.EmailFromToken(p.prevRaw)
		p.prevName = core.NameForEmail(m, p.prevEmail)
	}
	p.already = p.prevOK && p.prevName == name

	procs, err := a.Proc.List(context.Background())
	p.procErr = err
	p.apps, p.agys = platform.AntigravityProcesses(procs, a.Paths.AgyPath, a.Paths.AppPath)
	return p, nil
}

func (a *App) printPlan(name string, p *switchPlan, opts UseOptions) {
	a.out("switch: %s → %s (%s)", displayName(p.prevName, p.prevEmail), name, p.targetEmail)
	for _, pr := range p.apps {
		if opts.RestartApp {
			a.out("  desktop app: pid %d will be restarted", pr.PID)
		} else {
			a.out("  desktop app: pid %d is running (needs --restart-app)", pr.PID)
		}
	}
	for _, pr := range p.agys {
		a.out("  running agy: pid %d will keep its old account (reopen with agy -c)", pr.PID)
	}
	if p.procErr != nil {
		a.out("  warning: could not list processes: %v", p.procErr)
	}
	if p.prevOK && p.prevName == "" {
		a.out("  warning: the current login (%s) is not saved and would be lost", displayName("", p.prevEmail))
	}
}

// Use switches the live slot to the saved account name.
func (a *App) Use(name string, opts UseOptions) error {
	if opts.DryRun {
		p, err := a.planSwitch(name)
		if err != nil {
			return err
		}
		if p.already {
			a.out("already on %s", name)
			return nil
		}
		a.printPlan(name, p, opts)
		a.out("dry-run: no changes made")
		return nil
	}

	var (
		switched   bool
		relaunch   bool
		oldAgyPIDs []int
	)
	err := a.withLock(func() error {
		var err error
		switched, relaunch, oldAgyPIDs, err = a.switchLocked(name, opts)
		return err
	})
	// The app is relaunched whether the switch committed or rolled back: we
	// stopped it, so we put it back.
	if relaunch {
		a.relaunchApp()
	}
	if err != nil || !switched {
		return err
	}
	if opts.ReloadRuntime {
		rep := a.ReloadRuntime(context.Background(), false)
		a.printRuntimeReport(rep)
		if len(rep.Actions) > 0 || len(rep.Warnings) > 0 {
			a.audit("reload", name, "ok", fmt.Sprintf("%d actions, %d warnings", len(rep.Actions), len(rep.Warnings)), nil)
		}
	}
	if opts.StartGuardian && len(oldAgyPIDs) > 0 {
		if gerr := a.StartGuardian(name); gerr != nil {
			a.errf("warning: guardian could not be started: %v", gerr)
		} else {
			a.out("guardian started (bounded to old agy processes)")
		}
	}
	return nil
}

func (a *App) switchLocked(name string, opts UseOptions) (switched, appStopped bool, oldAgyPIDs []int, err error) {
	p, err := a.planSwitch(name)
	if err != nil {
		return false, false, nil, err
	}
	if p.already {
		a.out("already on %s", name)
		return false, false, nil, nil
	}
	a.printPlan(name, p, opts)

	fail := func(reason string, cause error) error {
		msg := reason
		if cause != nil {
			msg = reason + ": " + cause.Error()
		}
		a.audit("switch", name, "fail", msg, nil)
		if cause != nil {
			return fmt.Errorf("%s: %w", reason, cause)
		}
		return errors.New(reason)
	}

	// --- Preconditions: nothing has been modified yet. ---
	if p.procErr != nil {
		return false, false, nil, fail("cannot check for running Antigravity processes; not switching", p.procErr)
	}
	appPIDs, agyPIDs := pids(p.apps), pids(p.agys)
	if len(p.apps) > 0 && !opts.RestartApp {
		return false, false, nil, fmt.Errorf("desktop app is running (pid %v); pass --restart-app or close it first", appPIDs)
	}
	if p.prevOK && p.prevName == "" && !opts.DiscardCurrent {
		return false, false, nil, fmt.Errorf("the current login (%s) is not saved and would be lost; run `agy-slot save NAME` first, or pass --discard-current",
			displayName("", p.prevEmail))
	}
	prevScope, err := a.readScope()
	if err != nil {
		return false, false, nil, fail("cannot read the current scope file; not switching", err)
	}
	if p.prevOK && p.prevName != "" {
		// Preserve the outgoing account's token as it is now (it may have
		// been refreshed since the last save). Without this the only copy is
		// about to be overwritten, so a failure here stops the switch.
		s, err := a.snapshotLive(p.prevEmail, p.prevRaw)
		if err == nil {
			err = a.storeSnapshot(s)
		}
		if err != nil {
			return false, false, nil, fail(fmt.Sprintf("cannot preserve the current login (%s) in the vault; not switching", p.prevName), err)
		}
	}

	if len(p.apps) > 0 {
		appStopped = true
		if left := a.stopProcesses(appPIDs, 12*time.Second); len(left) > 0 {
			a.audit("switch", name, "fail", fmt.Sprintf("desktop app did not exit: %v", left), left)
			// Do not relaunch: some instances are still running.
			return false, false, nil, fmt.Errorf("desktop app did not exit: %v", left)
		}
	}

	// --- Transaction: from here every failure rolls back. ---
	scopeTouched := false
	rollback := func(reason string, cause error) error {
		var rbErrs []error
		if err := a.restoreLive(p.prevRaw, p.prevOK); err != nil {
			rbErrs = append(rbErrs, fmt.Errorf("live slot: %w", err))
		}
		if scopeTouched {
			if err := a.restoreScope(prevScope); err != nil {
				rbErrs = append(rbErrs, fmt.Errorf("scope file: %w", err))
			}
		}
		detail := reason
		if cause != nil {
			detail += ": " + cause.Error()
		}
		if len(rbErrs) > 0 {
			rbErr := errors.Join(rbErrs...)
			a.audit("switch", name, "fail", detail+"; ROLLBACK FAILED: "+rbErr.Error(), nil)
			hint := "log in again with agy"
			if p.prevName != "" {
				hint = fmt.Sprintf("its snapshot is intact, so retry with: agy-slot use %s", p.prevName)
			}
			return fmt.Errorf("%s; ROLLBACK FAILED (%v). The active login may be inconsistent. Previous account: %s — %s",
				detail, rbErr, displayName(p.prevName, p.prevEmail), hint)
		}
		a.audit("switch", name, "fail", detail+"; rolled back", nil)
		return fmt.Errorf("%s; rolled back to %s", detail, displayName(p.prevName, p.prevEmail))
	}

	if err := a.Live.Write(p.snap.Token); err != nil {
		return false, appStopped, nil, rollback("live slot write failed", err)
	}
	rb, ok, err := a.Live.Read()
	if err != nil {
		return false, appStopped, nil, rollback("readback failed after write", err)
	}
	if !ok {
		return false, appStopped, nil, rollback("readback found no login after write", nil)
	}
	if rbEmail := core.EmailFromToken(rb); rbEmail != p.targetEmail {
		return false, appStopped, nil, rollback(fmt.Sprintf("identity verification failed (live slot holds %q)", rbEmail), nil)
	}
	if !core.SameToken(rb, p.snap.Token) {
		return false, appStopped, nil, rollback("token verification failed (live slot differs from the snapshot)", nil)
	}

	scopeTouched = true
	if err := a.applyScope(p.snap.ScopeB64); err != nil {
		return false, appStopped, nil, rollback("scope file update failed", err)
	}

	now := a.now().UTC().Format(time.RFC3339)
	p.acc.LastUsedAt = now
	p.acc.UpdatedAt = now
	p.meta.LastSwitch = &core.LastSwitch{
		Account:     name,
		At:          now,
		FromEmail:   p.prevEmail,
		OldAgyPIDs:  agyPIDs,
		OldAppPIDs:  appPIDs,
		GuardianRun: opts.StartGuardian && len(agyPIDs) > 0,
	}
	if err := store.SaveMeta(a.Paths, p.meta); err != nil {
		return false, appStopped, nil, rollback("saving accounts.json failed", err)
	}
	a.audit("switch", name, "ok", fmt.Sprintf("from %s", displayName(p.prevName, p.prevEmail)), agyPIDs)
	a.out("switched to %s (%s)", name, p.targetEmail)
	return true, appStopped, agyPIDs, nil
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

// GuardianCheck runs one guardian tick. It returns keep=false when the
// guardian has nothing left to do. The whole decision is made under the state
// lock so it cannot interleave with a new switch.
func (a *App) GuardianCheck(name string) (keep bool, err error) {
	err = a.withLock(func() error {
		keep, err = a.guardianCheckLocked(name)
		return err
	})
	return keep, err
}

func (a *App) guardianCheckLocked(name string) (bool, error) {
	m, err := store.LoadMeta(a.Paths)
	if err != nil {
		return false, err
	}
	acc := m.Accounts[name]
	ls := m.LastSwitch
	// Account removed, or a newer switch happened: this guardian is obsolete.
	if acc == nil || ls == nil || ls.Account != name {
		return false, nil
	}
	target := core.NormalizeEmail(acc.Email)
	alive := a.alivePIDs(ls.OldAgyPIDs)
	if len(alive) == 0 {
		return false, nil
	}
	raw, ok, err := a.Live.Read()
	if err != nil {
		// Transient keyring trouble: change nothing, look again next tick.
		return true, nil
	}
	if !ok {
		// The user signed out. Never recreate a login.
		return false, nil
	}
	email := core.EmailFromToken(raw)
	if email == target {
		return true, nil
	}
	// Something replaced the slot. Only the identity we switched away from can
	// have come from an old agy process; anything else is the user logging in
	// and must be left alone.
	from := core.NormalizeEmail(ls.FromEmail)
	if from == "" || email != from {
		return false, nil
	}
	fromName := core.NameForEmail(m, email)
	if fromName == "" {
		return false, nil
	}
	snap, err := a.loadSnapshot(target)
	if err != nil {
		return false, err
	}
	if snap.Token == "" || core.EmailFromToken(snap.Token) != target {
		return false, fmt.Errorf("snapshot identity mismatch for %s", name)
	}
	// Keep what the old process wrote: it is the freshest token for that
	// account. If it cannot be preserved, leave the slot alone.
	s, err := a.snapshotLive(email, raw)
	if err == nil {
		err = a.storeSnapshot(s)
	}
	if err != nil {
		return false, fmt.Errorf("guardian could not preserve the token for %s; live slot left unchanged: %w", fromName, err)
	}
	cause := a.Live.Write(snap.Token)
	if cause == nil {
		rb, ok, rerr := a.Live.Read()
		if rerr == nil && ok && core.SameToken(rb, snap.Token) {
			a.audit("guardian_reapply", name, "ok", "old agy process overwrote live slot", alive)
			return true, nil
		}
		cause = errors.New("readback mismatch")
	}
	if rerr := a.restoreLive(raw, true); rerr != nil {
		a.audit("guardian_reapply", name, "fail", cause.Error()+"; RESTORE FAILED: "+rerr.Error(), alive)
		return false, fmt.Errorf("guardian re-apply failed (%v) and restore failed: %w", cause, rerr)
	}
	a.audit("guardian_reapply", name, "fail", cause.Error()+"; restored", alive)
	return false, fmt.Errorf("guardian re-apply failed: %w", cause)
}

func (a *App) alivePIDs(in []int) []int {
	alive := a.PIDAlive
	if alive == nil {
		alive = platform.PIDAlive
	}
	var out []int
	for _, pid := range in {
		if alive(pid) {
			out = append(out, pid)
		}
	}
	return out
}

// Follow is the guardian loop. timeout <= 0 uses the configured
// guardian_minutes bound.
func (a *App) Follow(ctx context.Context, name string, timeout time.Duration) error {
	if timeout <= 0 {
		s, err := store.LoadSettings(a.Paths)
		if err != nil {
			return err
		}
		timeout = time.Duration(s.GuardianMinutes) * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		keep, err := a.GuardianCheck(name)
		switch {
		case errors.Is(err, store.ErrLockTimeout):
			// A long switch holds the lock; look again on the next tick.
		case err != nil:
			return err
		case !keep:
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(guardianTick):
		}
	}
}

var guardianTick = 15 * time.Second
