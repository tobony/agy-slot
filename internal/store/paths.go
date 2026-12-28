package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/tobony/agy-slot/internal/core"
)

type Paths struct {
	Home         string
	DataDir      string
	AgyPath      string
	PaseoPath    string
	AppPath      string
	ScopeFile    string
	TokenFile    string
	TokenUnified string
	GuardMarker  string
}

func DefaultPaths() Paths {
	home, _ := os.UserHomeDir()
	if v := os.Getenv("AGY_SLOT_HOME"); v != "" {
		home = v
	}
	data := os.Getenv("AGY_SLOT_DATA_DIR")
	if data == "" {
		data = filepath.Join(home, ".local", "share", "agy-slot")
	}
	agy := os.Getenv("AGY_SLOT_AGY")
	if agy == "" {
		if p, err := exec.LookPath("agy"); err == nil {
			agy = p
		} else {
			agy = filepath.Join(home, ".local", "bin", "agy")
		}
	}
	app := os.Getenv("AGY_SLOT_APP")
	scope := os.Getenv("AGY_SLOT_SCOPE")
	paseo := os.Getenv("AGY_SLOT_PASEO")
	if paseo == "" {
		if p, err := exec.LookPath("paseo"); err == nil {
			paseo = p
		} else {
			paseo = filepath.Join(home, ".local", "bin", "paseo")
		}
	}
	tokenBase := filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	guard := filepath.Join(home, ".gemini", "antigravity-cli", "cache", "antigravity-keyring-unavailable")
	if runtime.GOOS == "darwin" {
		if app == "" {
			app = "/Applications/Antigravity.app"
		}
		if scope == "" {
			scope = filepath.Join(home, "Library", "Application Support", "antigravity", "credential-user-scope")
		}
	} else {
		if app == "" {
			app = "/opt/Antigravity/antigravity"
		}
		if scope == "" {
			scope = filepath.Join(home, ".config", "antigravity", "credential-user-scope")
		}
	}
	return Paths{
		Home:         home,
		DataDir:      data,
		AgyPath:      agy,
		PaseoPath:    paseo,
		AppPath:      app,
		ScopeFile:    scope,
		TokenFile:    tokenBase,
		TokenUnified: tokenBase + "-unified",
		GuardMarker:  guard,
	}
}

func (p Paths) AccountsPath() string  { return filepath.Join(p.DataDir, "accounts.json") }
func (p Paths) SettingsPath() string  { return filepath.Join(p.DataDir, "config.json") }
func (p Paths) StatePath() string     { return filepath.Join(p.DataDir, "watch_state.json") }
func (p Paths) HoldPath() string      { return filepath.Join(p.DataDir, "hold.json") }
func (p Paths) AuditPath() string     { return filepath.Join(p.DataDir, "audit.jsonl") }
func (p Paths) LockPath() string      { return filepath.Join(p.DataDir, ".lock") }
func (p Paths) VaultDir() string      { return filepath.Join(p.DataDir, "vault") }
func (p Paths) MasterKeyPath() string { return filepath.Join(p.DataDir, "master.key") }
func (p Paths) FollowLogPath() string { return filepath.Join(p.DataDir, "guardian.log") }

// EnsureDataDir creates the state directory as 0700 and refuses to use a
// location that is relative, not a directory, or owned by another user.
func (p Paths) EnsureDataDir() error {
	if !filepath.IsAbs(p.DataDir) {
		return fmt.Errorf("data directory %q is not an absolute path (is HOME set?)", p.DataDir)
	}
	if err := os.MkdirAll(p.DataDir, 0o700); err != nil {
		return err
	}
	st, err := os.Stat(p.DataDir)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("data directory %q is not a directory", p.DataDir)
	}
	if err := checkOwner(p.DataDir, st); err != nil {
		return err
	}
	if st.Mode().Perm() != 0o700 {
		if err := os.Chmod(p.DataDir, 0o700); err != nil {
			return err
		}
	}
	return nil
}

func WriteFileAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func WriteJSONAtomic(path string, v any, mode os.FileMode) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return WriteFileAtomic(path, b, mode)
}

func LoadJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return nil
	}
	return json.Unmarshal(b, v)
}

func LoadMeta(p Paths) (*core.Meta, error) {
	m := core.NewMeta()
	if err := LoadJSON(p.AccountsPath(), m); err != nil {
		return nil, fmt.Errorf("accounts.json: %w", err)
	}
	if m.Accounts == nil {
		m.Accounts = map[string]*core.Account{}
	}
	if m.Version == 0 {
		m.Version = 1
	}
	return m, nil
}

func SaveMeta(p Paths, m *core.Meta) error {
	if err := p.EnsureDataDir(); err != nil {
		return err
	}
	m.Version = 1
	return WriteJSONAtomic(p.AccountsPath(), m, 0o600)
}

func LoadSettings(p Paths) (core.Settings, error) {
	s := core.DefaultSettings()
	if err := LoadJSON(p.SettingsPath(), &s); err != nil {
		return s, fmt.Errorf("config.json: %w", err)
	}
	s.Normalize()
	return s, nil
}

func SaveSettings(p Paths, s core.Settings) error {
	s.Normalize()
	if err := p.EnsureDataDir(); err != nil {
		return err
	}
	return WriteJSONAtomic(p.SettingsPath(), s, 0o600)
}

func LoadState(p Paths) (*core.State, error) {
	st := core.NewState()
	if err := LoadJSON(p.StatePath(), st); err != nil {
		return nil, fmt.Errorf("watch_state.json: %w", err)
	}
	if st.Low == nil {
		st.Low = map[string]string{}
	}
	if st.Probed == nil {
		st.Probed = map[string]string{}
	}
	return st, nil
}

func SaveState(p Paths, st *core.State) error {
	if err := p.EnsureDataDir(); err != nil {
		return err
	}
	return WriteJSONAtomic(p.StatePath(), st, 0o600)
}

func LoadHold(p Paths) (*core.Hold, error) {
	h := &core.Hold{}
	if err := LoadJSON(p.HoldPath(), h); err != nil {
		return nil, err
	}
	if h.Account == "" || h.Until == "" {
		return nil, nil
	}
	return h, nil
}

func SaveHold(p Paths, h *core.Hold) error {
	if err := p.EnsureDataDir(); err != nil {
		return err
	}
	return WriteJSONAtomic(p.HoldPath(), h, 0o600)
}

func ClearHold(p Paths) error {
	err := os.Remove(p.HoldPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func AppendAudit(p Paths, ev core.AuditEvent) error {
	if err := p.EnsureDataDir(); err != nil {
		return err
	}
	b, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(p.AuditPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	return f.Sync()
}

func ReadAudit(p Paths, limit int) ([]core.AuditEvent, error) {
	b, err := readTail(p.AuditPath(), auditTailBytes)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if limit > 0 && len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	out := make([]core.AuditEvent, 0, len(lines))
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		var ev core.AuditEvent
		if err := json.Unmarshal([]byte(l), &ev); err == nil {
			out = append(out, ev)
		}
	}
	return out, nil
}

// auditTailBytes bounds how much of the append-only audit log is read back.
const auditTailBytes = 1 << 20

func readTail(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	partial := false
	if st.Size() > max {
		if _, err := f.Seek(st.Size()-max, 0); err != nil {
			return nil, err
		}
		partial = true
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	if partial {
		// Drop the first, probably truncated, line.
		if i := strings.IndexByte(string(b), '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	return b, nil
}
