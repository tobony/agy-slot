package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tobony/agy-slot/internal/core"
	"github.com/tobony/agy-slot/internal/store"
)

type UsageResult struct {
	Name        string          `json:"name"`
	Email       string          `json:"email,omitempty"`
	Rows        []core.UsageRow `json:"rows,omitempty"`
	Error       string          `json:"error,omitempty"`
	AuthExpired bool            `json:"auth_expired,omitempty"`
}

func (a *App) Usage() ([]core.UsageRow, error) {
	raw, ok, err := a.Live.Read()
	if err != nil {
		return nil, err
	}
	if !ok || raw == "" {
		return nil, core.ErrNoActiveAccount
	}
	res, err := a.runAgy(context.Background(), []string{"usage"}, nil, "")
	if err != nil {
		return nil, err
	}
	out := res.Stdout + "\n" + res.Stderr
	if core.LooksLikeAuthError(out) {
		return nil, core.ErrAuthExpired
	}
	rows, err := core.ParseUsage(res.Stdout)
	if err != nil {
		return nil, fmt.Errorf("agy usage output not understood (exit %d): %s", res.ExitCode, strings.TrimSpace(out))
	}
	return rows, nil
}

func tokenFormatLike(existing, decoded string) string {
	if strings.HasPrefix(existing, "go-keyring-base64:") || strings.HasPrefix(existing, "go-keyring-encoded:") {
		return core.EncodeKeyringValue(decoded)
	}
	return decoded
}

func (a *App) updateSnapshotFromProbe(name, decoded string) {
	lock, err := a.Lock()
	if err != nil {
		return
	}
	defer lock.Release()
	m, err := store.LoadMeta(a.Paths)
	if err != nil {
		return
	}
	acc := m.Accounts[name]
	if acc == nil {
		return
	}
	email := core.NormalizeEmail(core.EmailFromToken(decoded))
	if email != core.NormalizeEmail(acc.Email) {
		return
	}
	snap, err := a.loadSnapshot(acc.Email)
	if err != nil {
		return
	}
	curDecoded, err := core.DecodeKeyringValue(snap.Token)
	if err != nil {
		curDecoded = snap.Token
	}
	if curDecoded == decoded {
		return
	}
	snap.Token = tokenFormatLike(snap.Token, decoded)
	snap.Fingerprint = core.TokenFingerprint(snap.Token)
	snap.CapturedAt = a.now().UTC().Format(time.RFC3339)
	_ = a.storeSnapshot(snap)
}

func (a *App) probeUsage(name string, m *core.Meta) UsageResult {
	acc := m.Accounts[name]
	if acc == nil {
		return UsageResult{Name: name, Error: "account not found"}
	}
	if a.currentName(m) == name {
		rows, err := a.Usage()
		if err != nil {
			return UsageResult{Name: name, Email: acc.Email, Error: err.Error(), AuthExpired: errors.Is(err, core.ErrAuthExpired)}
		}
		return UsageResult{Name: name, Email: acc.Email, Rows: rows}
	}
	snap, err := a.loadSnapshot(acc.Email)
	if err != nil {
		return UsageResult{Name: name, Email: acc.Email, Error: err.Error()}
	}
	decoded, err := core.DecodeKeyringValue(snap.Token)
	if err != nil {
		return UsageResult{Name: name, Email: acc.Email, Error: "decode token: " + err.Error()}
	}
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		base = a.Paths.DataDir
	}
	_ = os.MkdirAll(base, 0o700)
	tmp, err := os.MkdirTemp(base, "agy-slot-probe-*")
	if err != nil {
		return UsageResult{Name: name, Email: acc.Email, Error: err.Error()}
	}
	defer os.RemoveAll(tmp)
	tokenPath := filepath.Join(tmp, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	if err := os.MkdirAll(filepath.Dir(tokenPath), 0o700); err != nil {
		return UsageResult{Name: name, Email: acc.Email, Error: err.Error()}
	}
	if err := store.WriteFileAtomic(tokenPath, []byte(decoded), 0o600); err != nil {
		return UsageResult{Name: name, Email: acc.Email, Error: err.Error()}
	}
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + tmp,
		"LANG=" + firstNonEmpty(os.Getenv("LANG"), "C.UTF-8"),
		"AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1",
	}
	res, err := a.runAgy(context.Background(), []string{"usage"}, env, tmp)
	if err != nil {
		return UsageResult{Name: name, Email: acc.Email, Error: err.Error()}
	}
	out := res.Stdout + "\n" + res.Stderr
	if core.LooksLikeAuthError(out) {
		return UsageResult{Name: name, Email: acc.Email, Error: "login expired", AuthExpired: true}
	}
	rows, err := core.ParseUsage(res.Stdout)
	if err != nil {
		return UsageResult{Name: name, Email: acc.Email, Error: fmt.Sprintf("usage parse failed: %s", strings.TrimSpace(out))}
	}
	for _, p := range []string{tokenPath + "-unified", tokenPath} {
		if b, err := os.ReadFile(p); err == nil && strings.TrimSpace(string(b)) != "" {
			if string(b) != decoded {
				a.updateSnapshotFromProbe(name, strings.TrimSpace(string(b)))
			}
			break
		}
	}
	return UsageResult{Name: name, Email: acc.Email, Rows: rows}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func (a *App) UsageAll() ([]UsageResult, error) {
	m, err := store.LoadMeta(a.Paths)
	if err != nil {
		return nil, err
	}
	if len(m.Order) == 0 {
		return nil, core.ErrNoAccounts
	}
	var out []UsageResult
	for _, n := range m.Order {
		r := a.probeUsage(n, m)
		if r.AuthExpired {
			_ = a.setExpired(n, true)
		} else if r.Error == "" {
			_ = a.setExpired(n, false)
		}
		out = append(out, r)
	}
	return out, nil
}

func (a *App) setExpired(name string, expired bool) error {
	lock, err := a.Lock()
	if err != nil {
		return err
	}
	defer lock.Release()
	m, err := store.LoadMeta(a.Paths)
	if err != nil {
		return err
	}
	acc := m.Accounts[name]
	if acc == nil {
		return core.ErrAccountNotFound
	}
	if expired {
		if acc.ExpiredAt == "" {
			acc.ExpiredAt = a.now().UTC().Format(time.RFC3339)
			return store.SaveMeta(a.Paths, m)
		}
		return nil
	}
	if acc.ExpiredAt != "" {
		acc.ExpiredAt = ""
		return store.SaveMeta(a.Paths, m)
	}
	return nil
}
