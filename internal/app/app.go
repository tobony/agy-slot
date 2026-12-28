package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tobony/agy-slot/internal/core"
	"github.com/tobony/agy-slot/internal/platform"
	"github.com/tobony/agy-slot/internal/secret"
	"github.com/tobony/agy-slot/internal/store"
	"github.com/tobony/agy-slot/internal/token"
	"github.com/tobony/agy-slot/internal/vault"
)

type App struct {
	Paths       store.Paths
	Live        token.Live
	Vault       *vault.Vault
	Secrets     secret.Store
	Proc        platform.Inspector
	Runner      platform.Runner
	Interactive platform.InteractiveRunner
	Notifier    platform.Notifier
	Service     platform.ServiceManager
	Clock       func() time.Time
	Out         io.Writer
	Err         io.Writer

	// Test seams; nil means the real implementation.
	PIDAlive      func(pid int) bool
	SpawnGuardian func(name string) error
}

func New(paths store.Paths, backendMode string) (*App, error) {
	if backendMode == "" {
		backendMode = os.Getenv("AGY_SLOT_BACKEND")
	}
	backendMode = strings.ToLower(strings.TrimSpace(backendMode))
	if backendMode == "" {
		backendMode = "auto"
	}
	// Reject typos up front: silently falling back to another backend would
	// put tokens somewhere the user did not choose.
	if !token.ValidMode(backendMode) {
		return nil, fmt.Errorf("unknown AGY_SLOT_BACKEND %q (want auto, keyring, or file)", backendMode)
	}
	if err := paths.EnsureDataDir(); err != nil {
		return nil, err
	}
	useKeyring := false
	switch backendMode {
	case "keyring":
		if !secret.KeyringAvailable() {
			return nil, fmt.Errorf("AGY_SLOT_BACKEND=keyring but no usable OS keyring was found; use AGY_SLOT_BACKEND=file on headless systems")
		}
		useKeyring = true
	case "auto":
		useKeyring = secret.KeyringAvailable()
	}
	var st secret.Store
	if useKeyring {
		st = secret.NewKeyringStore()
	} else {
		key, err := secret.LoadOrCreateMasterKey(paths.MasterKeyPath())
		if err != nil {
			return nil, err
		}
		st, err = secret.NewFileStore(paths.VaultDir(), key)
		if err != nil {
			return nil, err
		}
	}
	live, err := token.New(paths, backendMode, useKeyring)
	if err != nil {
		return nil, err
	}
	return NewWithDeps(paths, live, vault.New(st), st, platform.PSInspector{}, platform.ExecRunner{}, platform.OSNotifier{}, platform.NewServiceManager()), nil
}

func NewWithDeps(paths store.Paths, live token.Live, v *vault.Vault, st secret.Store, proc platform.Inspector, runner platform.Runner, notifier platform.Notifier, svc platform.ServiceManager) *App {
	if proc == nil {
		proc = platform.PSInspector{}
	}
	if runner == nil {
		runner = platform.ExecRunner{}
	}
	interactive, _ := runner.(platform.InteractiveRunner)
	if interactive == nil {
		interactive = platform.ExecRunner{}
	}
	if notifier == nil {
		notifier = platform.OSNotifier{}
	}
	if svc == nil {
		svc = platform.NewServiceManager()
	}
	return &App{
		Paths:       paths,
		Live:        live,
		Vault:       v,
		Secrets:     st,
		Proc:        proc,
		Runner:      runner,
		Interactive: interactive,
		Notifier:    notifier,
		Service:     svc,
		Clock:       time.Now,
		Out:         os.Stdout,
		Err:         os.Stderr,
	}
}

// maxHoldHours mirrors the upper bound enforced by Settings.Normalize.
const maxHoldHours = 720

func (a *App) now() time.Time {
	if a.Clock == nil {
		return time.Now()
	}
	return a.Clock()
}

func (a *App) out(format string, args ...any)  { fmt.Fprintf(a.Out, format+"\n", args...) }
func (a *App) errf(format string, args ...any) { fmt.Fprintf(a.Err, format+"\n", args...) }

func (a *App) audit(action, account, result, reason string, pids []int) {
	_ = store.AppendAudit(a.Paths, core.AuditEvent{
		Time:    a.now().UTC().Format(time.RFC3339),
		Action:  action,
		Account: account,
		Result:  result,
		Reason:  core.Redact(reason),
		PIDs:    pids,
		Version: core.Version,
	})
}

func (a *App) currentEmail() (string, string, error) {
	raw, ok, err := a.Live.Read()
	if err != nil {
		return "", "", err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return "", "", core.ErrNoActiveAccount
	}
	return core.EmailFromToken(raw), raw, nil
}

func (a *App) currentName(m *core.Meta) string {
	email, _, err := a.currentEmail()
	if err != nil {
		return ""
	}
	return core.NameForEmail(m, email)
}

// withLock runs fn while holding the cross-process state lock. Every
// read-modify-write of accounts.json, config.json, the vault, or the live slot
// goes through it. The lock is not re-entrant: fn must not call withLock.
func (a *App) withLock(fn func() error) error {
	lock, err := a.Paths.AcquireLock()
	if err != nil {
		return err
	}
	defer lock.Release()
	return fn()
}

func (a *App) readScope() ([]byte, error) {
	b, err := os.ReadFile(a.Paths.ScopeFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return b, nil
}

func (a *App) activeHold() (*core.Hold, error) {
	h, err := store.LoadHold(a.Paths)
	if err != nil || h == nil {
		return nil, err
	}
	until, err := time.Parse(time.RFC3339, h.Until)
	if err != nil || !until.After(a.now()) {
		_ = store.ClearHold(a.Paths)
		return nil, nil
	}
	// A hold further out than the configured maximum means the clock or the
	// file is wrong; do not let it pin an account indefinitely.
	if until.After(a.now().Add(maxHoldHours * time.Hour)) {
		_ = store.ClearHold(a.Paths)
		return nil, nil
	}
	return h, nil
}

func (a *App) serviceStatus() platform.ServiceStatus {
	st, err := a.Service.Status()
	if err != nil {
		return platform.ServiceStatus{Name: a.Service.Kind(), Detail: err.Error()}
	}
	return st
}

func (a *App) runAgy(ctx context.Context, args []string, env []string, dir string) (platform.Result, error) {
	if !filepath.IsAbs(a.Paths.AgyPath) {
		return platform.Result{}, fmt.Errorf("agy path %q is not absolute; set AGY_SLOT_AGY", a.Paths.AgyPath)
	}
	return a.Runner.Run(ctx, platform.Cmd{
		Path:    a.Paths.AgyPath,
		Args:    args,
		Env:     env,
		Dir:     dir,
		Timeout: 120 * time.Second,
	})
}
