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
	"github.com/tobony/agy-slot/internal/platform"
	"github.com/tobony/agy-slot/internal/store"
)

type UsageResult struct {
	Name        string          `json:"name"`
	Email       string          `json:"email,omitempty"`
	Rows        []core.UsageRow `json:"rows,omitempty"`
	Error       string          `json:"error,omitempty"`
	AuthExpired bool            `json:"auth_expired,omitempty"`
}

// Usage runs the official `agy usage` for the active login.
func (a *App) Usage() ([]core.UsageRow, error) {
	return a.usage(context.Background())
}

func (a *App) usage(ctx context.Context) ([]core.UsageRow, error) {
	raw, ok, err := a.Live.Read()
	if err != nil {
		return nil, err
	}
	if !ok || raw == "" {
		return nil, core.ErrNoActiveAccount
	}
	res, err := a.runAgy(ctx, []string{"usage"}, nil, "")
	if err != nil {
		return nil, err
	}
	return interpretUsage(res)
}

// interpretUsage turns an `agy usage` result into rows. It is fail-safe: a
// non-zero exit or unparseable output is an error (callers then do not
// switch), and the auth-expired heuristic only applies when no usage table
// could be parsed. agy's output is untrusted text, so it is redacted and
// truncated before it reaches an error message or log.
func interpretUsage(res platform.Result) ([]core.UsageRow, error) {
	rows, perr := core.ParseUsage(res.Stdout)
	if perr == nil && res.ExitCode == 0 {
		return rows, nil
	}
	out := res.Stdout + "\n" + res.Stderr
	if core.LooksLikeAuthError(out) {
		return nil, core.ErrAuthExpired
	}
	return nil, fmt.Errorf("agy usage output not understood (exit %d): %s", res.ExitCode, core.Redact(out))
}

func tokenFormatLike(existing, decoded string) string {
	if strings.HasPrefix(existing, "go-keyring-base64:") || strings.HasPrefix(existing, "go-keyring-encoded:") {
		return core.EncodeKeyringValue(decoded)
	}
	return decoded
}

// updateSnapshotFromProbe stores a token that agy refreshed during a probe.
// probed is the snapshot token the probe started from: if the snapshot has
// changed since (a switch or save happened meanwhile), the refresh is dropped
// rather than overwriting newer data.
func (a *App) updateSnapshotFromProbe(name, probed, decoded string) {
	_ = a.withLock(func() error {
		m, err := store.LoadMeta(a.Paths)
		if err != nil {
			return err
		}
		acc := m.Accounts[name]
		if acc == nil {
			return nil
		}
		if core.EmailFromToken(decoded) != core.NormalizeEmail(acc.Email) {
			return nil
		}
		if a.currentName(m) == name {
			// The account became live during the probe; the live slot is the
			// source of truth now.
			return nil
		}
		snap, err := a.loadSnapshot(acc.Email)
		if err != nil {
			return err
		}
		if !core.SameToken(snap.Token, probed) || core.SameToken(snap.Token, decoded) {
			return nil
		}
		snap.Token = tokenFormatLike(snap.Token, decoded)
		snap.Fingerprint = core.TokenFingerprint(snap.Token)
		snap.CapturedAt = a.now().UTC().Format(time.RFC3339)
		return a.storeSnapshot(snap)
	})
}

// probeBase picks where the short-lived probe HOME is created: the per-user
// runtime tmpfs when there is one, otherwise the private data directory.
func (a *App) probeBase() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(d) {
		if st, err := os.Stat(d); err == nil && st.IsDir() && st.Mode().Perm()&0o077 == 0 {
			return d
		}
	}
	return a.Paths.DataDir
}

const probePrefix = "agy-slot-probe-"

// sweepStaleProbes removes probe directories left behind by a killed run.
// Each holds a plaintext token, so they must not outlive the probe.
func (a *App) sweepStaleProbes(base string) {
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-10 * time.Minute)
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), probePrefix) {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.RemoveAll(filepath.Join(base, e.Name()))
		}
	}
}

func (a *App) probeUsage(ctx context.Context, name string, m *core.Meta) UsageResult {
	acc := m.Accounts[name]
	if acc == nil {
		return UsageResult{Name: name, Error: "account not found"}
	}
	if a.currentName(m) == name {
		rows, err := a.usage(ctx)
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
	base := a.probeBase()
	a.sweepStaleProbes(base)
	tmp, err := os.MkdirTemp(base, probePrefix+"*")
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
	res, err := a.runAgy(ctx, []string{"usage"}, env, tmp)
	if err != nil {
		return UsageResult{Name: name, Email: acc.Email, Error: err.Error()}
	}
	rows, err := interpretUsage(res)
	if errors.Is(err, core.ErrAuthExpired) {
		return UsageResult{Name: name, Email: acc.Email, Error: "login expired", AuthExpired: true}
	}
	if err != nil {
		return UsageResult{Name: name, Email: acc.Email, Error: err.Error()}
	}
	for _, p := range []string{tokenPath + "-unified", tokenPath} {
		if b, err := os.ReadFile(p); err == nil && strings.TrimSpace(string(b)) != "" {
			if refreshed := strings.TrimSpace(string(b)); refreshed != strings.TrimSpace(decoded) {
				a.updateSnapshotFromProbe(name, snap.Token, refreshed)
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
		r := a.probeUsage(context.Background(), n, m)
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
	return a.withLock(func() error {
		m, err := store.LoadMeta(a.Paths)
		if err != nil {
			return err
		}
		acc := m.Accounts[name]
		if acc == nil {
			return core.ErrAccountNotFound
		}
		if expired == (acc.ExpiredAt != "") {
			return nil
		}
		acc.ExpiredAt = ""
		if expired {
			acc.ExpiredAt = a.now().UTC().Format(time.RFC3339)
		}
		return store.SaveMeta(a.Paths, m)
	})
}
