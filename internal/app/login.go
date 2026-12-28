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

type LoginOptions struct {
	NoBrowser bool
}

// tempScopePath is the account-scope file agy creates under an isolated HOME.
func tempScopePath(home string) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "antigravity", "credential-user-scope")
	}
	return filepath.Join(home, ".config", "antigravity", "credential-user-scope")
}

func isKeyringLive(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "keyring") || strings.Contains(n, "keychain")
}

func (a *App) tokenForBackend(raw string) string {
	if isKeyringLive(a.Live.Name()) {
		return core.EncodeKeyringValue(raw)
	}
	return raw
}

func envWith(overrides map[string]string) []string {
	env := os.Environ()
	out := make([]string, 0, len(env)+len(overrides))
	seen := map[string]bool{}
	for _, kv := range env {
		k := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			k = kv[:i]
		}
		if v, ok := overrides[k]; ok {
			out = append(out, k+"="+v)
			seen[k] = true
			continue
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		if !seen[k] {
			out = append(out, k+"="+v)
		}
	}
	return out
}

// Login runs the official agy login flow in an isolated temporary HOME and
// stores only the resulting credential snapshot. The live login, keyring,
// conversations, settings, and project state are never touched.
func (a *App) Login(name string, opts LoginOptions) error {
	name = strings.TrimSpace(name)
	if err := core.ValidateAlias(name); err != nil {
		return err
	}

	var email string
	err := func() error {
		base := os.Getenv("XDG_RUNTIME_DIR")
		if base == "" {
			base = a.Paths.DataDir
		}
		if err := os.MkdirAll(base, 0o700); err != nil {
			return err
		}
		tmp, err := os.MkdirTemp(base, "agy-slot-login-*")
		if err != nil {
			return err
		}
		if err := os.Chmod(tmp, 0o700); err != nil {
			os.RemoveAll(tmp)
			return err
		}
		defer os.RemoveAll(tmp)

		args := []string{"login"}
		if opts.NoBrowser {
			args = append(args, "--no-browser")
		}
		env := envWith(map[string]string{
			"HOME":                             tmp,
			"AGY_CLI_FORCE_FILE_TOKEN_STORAGE": "1",
			"XDG_CONFIG_HOME":                  filepath.Join(tmp, ".config"),
			"XDG_DATA_HOME":                    filepath.Join(tmp, ".local", "share"),
			"XDG_STATE_HOME":                   filepath.Join(tmp, ".local", "state"),
			"XDG_CACHE_HOME":                   filepath.Join(tmp, ".cache"),
		})
		interactive := a.Interactive
		if interactive == nil {
			interactive = platform.ExecRunner{}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		code, err := interactive.RunInteractive(ctx, platform.Cmd{
			Path: a.Paths.AgyPath,
			Args: args,
			Env:  env,
			Dir:  tmp,
		})
		if err != nil {
			return fmt.Errorf("agy login could not run: %w", err)
		}
		if code != 0 {
			return fmt.Errorf("agy login exited with code %d", code)
		}

		baseToken := filepath.Join(tmp, ".gemini", "antigravity-cli", "antigravity-oauth-token")
		var raw string
		for _, p := range []string{baseToken + "-unified", baseToken} {
			b, rerr := os.ReadFile(p)
			if rerr == nil && strings.TrimSpace(string(b)) != "" {
				raw = strings.TrimSpace(string(b))
				break
			}
		}
		if raw == "" {
			return errors.New("agy login did not write an OAuth token in the isolated HOME")
		}
		email = core.EmailFromToken(raw)
		if email == "" {
			return errors.New("cannot determine email from the isolated login token")
		}
		token := a.tokenForBackend(raw)

		var scopeB64 string
		if b, rerr := os.ReadFile(tempScopePath(tmp)); rerr == nil && len(b) > 0 {
			scopeB64 = base64.StdEncoding.EncodeToString(b)
		}

		return a.withLock(func() error {
			m, err := store.LoadMeta(a.Paths)
			if err != nil {
				return err
			}
			if other := core.NameForEmail(m, email); other != "" && other != name {
				return fmt.Errorf("%w: %s is already saved as %q", core.ErrAccountExists, email, other)
			}
			acc := m.Accounts[name]
			if acc != nil && core.NormalizeEmail(acc.Email) != email {
				return fmt.Errorf("%w: %q is bound to %s; use another name or rename/remove it first",
					core.ErrAccountExists, name, acc.Email)
			}
			now := a.now().UTC().Format(time.RFC3339)
			snap := core.Snapshot{
				Version:     1,
				Token:       token,
				ScopeB64:    scopeB64,
				CapturedAt:  now,
				Email:       email,
				Fingerprint: core.TokenFingerprint(token),
			}
			if err := a.storeSnapshot(snap); err != nil {
				return err
			}
			if acc == nil {
				acc = &core.Account{ID: "email:" + email, Alias: name, Email: email, CreatedAt: now}
				m.Accounts[name] = acc
				m.Order = append(m.Order, name)
			}
			acc.Email = email
			acc.ID = "email:" + email
			acc.Alias = name
			acc.UpdatedAt = now
			acc.ExpiredAt = ""
			return store.SaveMeta(a.Paths, m)
		})
	}()
	if err != nil {
		a.audit("login", name, "fail", err.Error(), nil)
		return err
	}
	a.audit("login", name, "ok", "isolated HOME login; live slot unchanged", nil)
	a.out("logged in %s (%s) in an isolated HOME; live login unchanged", name, email)
	return nil
}
