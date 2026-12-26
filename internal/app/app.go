package app

import (
	"context"
	"fmt"
	"io"
	"os"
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
	Paths    store.Paths
	Live     token.Live
	Vault    *vault.Vault
	Secrets  secret.Store
	Proc     platform.Inspector
	Runner   platform.Runner
	Notifier platform.Notifier
	Service  platform.ServiceManager
	Clock    func() time.Time
	Out      io.Writer
	Err      io.Writer
}

func New(paths store.Paths, backendMode string) (*App, error) {
	if err := paths.EnsureDataDir(); err != nil {
		return nil, err
	}
	if backendMode == "" {
		backendMode = os.Getenv("AGY_SLOT_BACKEND")
	}
	if backendMode == "" {
		backendMode = "auto"
	}
	var st secret.Store
	var err error
	switch strings.ToLower(backendMode) {
	case "file":
		key, kerr := secret.LoadOrCreateMasterKey(paths.MasterKeyPath())
		if kerr != nil {
			return nil, kerr
		}
		st, err = secret.NewFileStore(paths.VaultDir(), key)
	case "keyring":
		st = secret.NewKeyringStore()
	default:
		if secret.KeyringAvailable() {
			st = secret.NewKeyringStore()
		} else {
			key, kerr := secret.LoadOrCreateMasterKey(paths.MasterKeyPath())
			if kerr != nil {
				return nil, kerr
			}
			st, err = secret.NewFileStore(paths.VaultDir(), key)
		}
	}
	if err != nil {
		return nil, err
	}
	live := token.New(paths, backendMode)
	return NewWithDeps(paths, live, vault.New(st), st, platform.PSInspector{}, platform.ExecRunner{}, platform.OSNotifier{}, platform.NewServiceManager()), nil
}

func NewWithDeps(paths store.Paths, live token.Live, v *vault.Vault, st secret.Store, proc platform.Inspector, runner platform.Runner, notifier platform.Notifier, svc platform.ServiceManager) *App {
	if proc == nil {
		proc = platform.PSInspector{}
	}
	if runner == nil {
		runner = platform.ExecRunner{}
	}
	if notifier == nil {
		notifier = platform.OSNotifier{}
	}
	if svc == nil {
		svc = platform.NewServiceManager()
	}
	return &App{
		Paths:    paths,
		Live:     live,
		Vault:    v,
		Secrets:  st,
		Proc:     proc,
		Runner:   runner,
		Notifier: notifier,
		Service:  svc,
		Clock:    time.Now,
		Out:      os.Stdout,
		Err:      os.Stderr,
	}
}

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
		Reason:  reason,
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
	if err != nil || email == "" {
		return ""
	}
	for n, acc := range m.Accounts {
		if core.NormalizeEmail(acc.Email) == email {
			return n
		}
	}
	return ""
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
	return a.Runner.Run(ctx, platform.Cmd{
		Path:    a.Paths.AgyPath,
		Args:    args,
		Env:     env,
		Dir:     dir,
		Timeout: 120 * time.Second,
	})
}
