package core

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const (
	Version = "0.1.0"

	ChunkSizeDefault = 3000
)

var (
	ErrNoActiveAccount = errors.New("no active Antigravity login found")
	ErrAccountNotFound = errors.New("account not found")
	ErrAccountExists   = errors.New("account already exists with a different name")
	ErrExpired         = errors.New("account login is expired")
	ErrNoAccounts      = errors.New("no saved accounts")
	ErrUnsupported     = errors.New("not supported on this platform")
	ErrAuthExpired     = errors.New("antigravity login expired")
)

type Account struct {
	ID         string `json:"id"`
	Alias      string `json:"alias"`
	Email      string `json:"email"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
	ExpiredAt  string `json:"expired_at,omitempty"`
	LastUsedAt string `json:"last_used_at,omitempty"`
}

type LastSwitch struct {
	Account     string `json:"account"`
	At          string `json:"at"`
	OldAgyPIDs  []int  `json:"old_agy_pids,omitempty"`
	OldAppPIDs  []int  `json:"old_app_pids,omitempty"`
	GuardianRun bool   `json:"guardian_run,omitempty"`
}

type Meta struct {
	Version    int                 `json:"version"`
	Order      []string            `json:"order"`
	Accounts   map[string]*Account `json:"accounts"`
	LastSwitch *LastSwitch         `json:"last_switch,omitempty"`
}

func NewMeta() *Meta {
	return &Meta{Version: 1, Accounts: map[string]*Account{}}
}

type Settings struct {
	AutoSwitch         bool    `json:"auto_switch"`
	IntervalMin        int     `json:"interval_min"`
	ThresholdPct       int     `json:"threshold_pct"`
	HoldHours          float64 `json:"hold_hours"`
	MaxSwitchesPerHour int     `json:"max_switches_per_hour"`
	Scope              string  `json:"scope"`
	Notify             bool    `json:"notify"`
	Guard              bool    `json:"guard"`
	RestartDesktopApp  bool    `json:"restart_desktop_app"`
	GuardianMinutes    int     `json:"guardian_minutes"`
}

func DefaultSettings() Settings {
	return Settings{
		AutoSwitch:         false,
		IntervalMin:        10,
		ThresholdPct:       5,
		HoldHours:          1,
		MaxSwitchesPerHour: 2,
		Scope:              "Gemini",
		Notify:             true,
		Guard:              false,
		RestartDesktopApp:  false,
		GuardianMinutes:    120,
	}
}

func (s *Settings) Normalize() {
	d := DefaultSettings()
	if s.IntervalMin <= 0 {
		s.IntervalMin = d.IntervalMin
	}
	if s.MaxSwitchesPerHour <= 0 {
		s.MaxSwitchesPerHour = d.MaxSwitchesPerHour
	}
	if s.Scope == "" {
		s.Scope = d.Scope
	}
	if s.GuardianMinutes <= 0 {
		s.GuardianMinutes = d.GuardianMinutes
	}
	if s.IntervalMin < 1 {
		s.IntervalMin = 1
	}
	if s.IntervalMin > 1440 {
		s.IntervalMin = 1440
	}
	if s.ThresholdPct < 0 {
		s.ThresholdPct = 0
	}
	if s.ThresholdPct > 99 {
		s.ThresholdPct = 99
	}
	if s.HoldHours < 0 {
		s.HoldHours = 0
	}
	if s.HoldHours > 720 {
		s.HoldHours = 720
	}
	if s.GuardianMinutes < 0 {
		s.GuardianMinutes = 0
	}
	if s.GuardianMinutes > 2880 {
		s.GuardianMinutes = 2880
	}
}

type State struct {
	Low      map[string]string `json:"low,omitempty"`
	Probed   map[string]string `json:"probed,omitempty"`
	Notified string            `json:"notified,omitempty"`
}

func NewState() *State {
	return &State{Low: map[string]string{}, Probed: map[string]string{}}
}

type Hold struct {
	Account string `json:"account"`
	Until   string `json:"until"`
}

type Snapshot struct {
	Version     int    `json:"version"`
	Token       string `json:"token"`
	ScopeB64    string `json:"scope_b64,omitempty"`
	CapturedAt  string `json:"captured_at"`
	AgyVersion  string `json:"agy_version,omitempty"`
	Email       string `json:"email,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

type UsageRow struct {
	Category  string     `json:"category"`
	Label     string     `json:"label"`
	Remaining int        `json:"remaining_pct"`
	Reset     *time.Time `json:"reset,omitempty"`
}

type AuditEvent struct {
	Time    string `json:"time"`
	Action  string `json:"action"`
	Account string `json:"account,omitempty"`
	Result  string `json:"result"`
	Reason  string `json:"reason,omitempty"`
	PIDs    []int  `json:"pids,omitempty"`
	Version string `json:"version,omitempty"`
}

func NormalizeEmail(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func DecodeKeyringValue(raw string) (string, error) {
	const b64 = "go-keyring-base64:"
	const hx = "go-keyring-encoded:"
	if strings.HasPrefix(raw, b64) {
		b, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(raw, b64))
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	if strings.HasPrefix(raw, hx) {
		b, err := hex.DecodeString(strings.TrimPrefix(raw, hx))
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	return raw, nil
}

func EncodeKeyringValue(raw string) string {
	if strings.HasPrefix(raw, "go-keyring-") {
		return raw
	}
	return "go-keyring-base64:" + base64.StdEncoding.EncodeToString([]byte(raw))
}

func EmailFromToken(raw string) string {
	tok, err := DecodeKeyringValue(raw)
	if err != nil {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(tok), &m); err != nil {
		return ""
	}
	for _, k := range []string{"id_token_email", "email"} {
		if v, ok := m[k].(string); ok && v != "" {
			return NormalizeEmail(v)
		}
	}
	return ""
}

func TokenFingerprint(raw string) string {
	tok, err := DecodeKeyringValue(raw)
	if err != nil {
		tok = raw
	}
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:8])
}

func VaultKey(email string) string {
	sum := sha256.Sum256([]byte("snapshot:" + NormalizeEmail(email)))
	return hex.EncodeToString(sum[:12])
}

func IsLow(rows []UsageRow, threshold int, scope string) []UsageRow {
	scope = strings.ToLower(strings.TrimSpace(scope))
	var out []UsageRow
	for _, r := range rows {
		if r.Remaining > threshold {
			continue
		}
		if scope != "" && scope != "all" {
			hay := strings.ToLower(r.Category + " " + r.Label)
			if !strings.Contains(hay, scope) {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

func NextName(m *Meta, current string) (string, error) {
	if len(m.Order) < 2 {
		return "", ErrNoAccounts
	}
	idx := -1
	for i, n := range m.Order {
		if n == current {
			idx = i
			break
		}
	}
	for step := 1; step <= len(m.Order); step++ {
		n := m.Order[(idx+step)%len(m.Order)]
		if a := m.Accounts[n]; a != nil && a.ExpiredAt == "" {
			return n, nil
		}
	}
	return "", ErrExpired
}

func NowRFC3339(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
