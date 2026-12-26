package app

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/tobony/agy-slot/internal/core"
	"github.com/tobony/agy-slot/internal/store"
)

type StatusReport struct {
	Current   string          `json:"current,omitempty"`
	Email     string          `json:"email,omitempty"`
	Backend   string          `json:"backend"`
	Vault     string          `json:"vault"`
	Accounts  []*core.Account `json:"accounts"`
	Order     []string        `json:"order"`
	Settings  core.Settings   `json:"settings"`
	Service   string          `json:"service"`
	ServiceOn bool            `json:"service_active"`
	Hold      *core.Hold      `json:"hold,omitempty"`
	Usage     []core.UsageRow `json:"usage,omitempty"`
	UsageErr  string          `json:"usage_error,omitempty"`
}

func (a *App) snapshotLive(email, raw string) (core.Snapshot, error) {
	scope, err := a.readScope()
	if err != nil {
		return core.Snapshot{}, err
	}
	s := core.Snapshot{
		Version:     1,
		Token:       raw,
		CapturedAt:  a.now().UTC().Format(time.RFC3339),
		Email:       core.NormalizeEmail(email),
		Fingerprint: core.TokenFingerprint(raw),
	}
	if scope != nil {
		s.ScopeB64 = base64.StdEncoding.EncodeToString(scope)
	}
	return s, nil
}

func (a *App) storeSnapshot(s core.Snapshot) error {
	if s.Email == "" {
		return fmt.Errorf("snapshot has no email")
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return a.Vault.Put(core.VaultKey(s.Email), b)
}

func (a *App) loadSnapshot(email string) (core.Snapshot, error) {
	var s core.Snapshot
	b, err := a.Vault.Get(core.VaultKey(email))
	if err != nil {
		return s, fmt.Errorf("snapshot for %s in %s: %w", email, a.Vault.StoreName(), err)
	}
	if err := json.Unmarshal(b, &s); err != nil {
		// json errors can quote input bytes; the input here is a token.
		return core.Snapshot{}, fmt.Errorf("snapshot for %s is not valid JSON", email)
	}
	if s.Email == "" {
		s.Email = core.NormalizeEmail(core.EmailFromToken(s.Token))
	}
	if s.Version == 0 {
		s.Version = 1
	}
	return s, nil
}

func (a *App) SaveAccount(name string) error {
	name = strings.TrimSpace(name)
	if err := core.ValidateAlias(name); err != nil {
		return err
	}
	var email string
	err := a.withLock(func() error {
		// Read the live slot and the metadata under the lock so a concurrent
		// switch cannot slip a different login in between.
		var raw string
		var err error
		email, raw, err = a.currentEmail()
		if err != nil {
			return err
		}
		if email == "" {
			return fmt.Errorf("cannot determine email from active token")
		}
		m, err := store.LoadMeta(a.Paths)
		if err != nil {
			return err
		}
		if other := core.NameForEmail(m, email); other != "" && other != name {
			return fmt.Errorf("%w: %s is already saved as %q", core.ErrAccountExists, email, other)
		}
		acc := m.Accounts[name]
		if acc != nil && core.NormalizeEmail(acc.Email) != email {
			// Re-pointing an alias would delete another account's snapshot.
			return fmt.Errorf("%w: %q is bound to %s; rename or remove it before saving %s under that name",
				core.ErrAccountExists, name, acc.Email, email)
		}
		snap, err := a.snapshotLive(email, raw)
		if err != nil {
			return err
		}
		if err := a.storeSnapshot(snap); err != nil {
			return err
		}
		now := a.now().UTC().Format(time.RFC3339)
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
	if err != nil {
		return err
	}
	a.audit("save", name, "ok", "", nil)
	a.out("saved %s (%s)", name, email)
	return nil
}

func (a *App) ListAccounts() ([]*core.Account, string, error) {
	m, err := store.LoadMeta(a.Paths)
	if err != nil {
		return nil, "", err
	}
	cur := a.currentName(m)
	var out []*core.Account
	for _, n := range m.Order {
		if acc := m.Accounts[n]; acc != nil {
			cp := *acc
			out = append(out, &cp)
		}
	}
	return out, cur, nil
}

func (a *App) Status(quick bool) (StatusReport, error) {
	m, err := store.LoadMeta(a.Paths)
	if err != nil {
		return StatusReport{}, err
	}
	s, err := store.LoadSettings(a.Paths)
	if err != nil {
		return StatusReport{}, err
	}
	cur := a.currentName(m)
	rep := StatusReport{
		Current:  cur,
		Backend:  a.Live.Name(),
		Vault:    a.Vault.StoreName(),
		Order:    append([]string{}, m.Order...),
		Settings: s,
	}
	if email, _, err := a.currentEmail(); err == nil {
		rep.Email = email
	}
	for _, n := range m.Order {
		if acc := m.Accounts[n]; acc != nil {
			cp := *acc
			rep.Accounts = append(rep.Accounts, &cp)
		}
	}
	st := a.serviceStatus()
	rep.Service = st.Name
	rep.ServiceOn = st.Active
	rep.Hold, _ = a.activeHold()
	if !quick && cur != "" {
		rows, err := a.Usage()
		if err != nil {
			rep.UsageErr = err.Error()
		} else {
			rep.Usage = rows
		}
	}
	return rep, nil
}

func (a *App) RemoveAccount(name string) error {
	err := a.withLock(func() error {
		m, err := store.LoadMeta(a.Paths)
		if err != nil {
			return err
		}
		acc := m.Accounts[name]
		if acc == nil {
			return fmt.Errorf("%w: %s", core.ErrAccountNotFound, name)
		}
		// Drop the metadata first: if the vault delete then fails, the account
		// is gone from rotation and the leftover chunks are reported, instead
		// of leaving a listed account whose snapshot is half deleted.
		delete(m.Accounts, name)
		var order []string
		for _, n := range m.Order {
			if n != name {
				order = append(order, n)
			}
		}
		m.Order = order
		if m.LastSwitch != nil && m.LastSwitch.Account == name {
			m.LastSwitch = nil
		}
		if err := store.SaveMeta(a.Paths, m); err != nil {
			return err
		}
		if h, _ := store.LoadHold(a.Paths); h != nil && h.Account == name {
			_ = store.ClearHold(a.Paths)
		}
		if err := a.Vault.Delete(core.VaultKey(acc.Email)); err != nil {
			a.audit("remove", name, "partial", "vault delete: "+err.Error(), nil)
			return fmt.Errorf("removed %s from the account list, but its stored snapshot could not be fully deleted from %s: %w", name, a.Vault.StoreName(), err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	a.audit("remove", name, "ok", "", nil)
	a.out("removed %s", name)
	return nil
}

func (a *App) RenameAccount(oldName, newName string) error {
	if oldName == "" {
		return fmt.Errorf("old and new names are required")
	}
	if err := core.ValidateAlias(newName); err != nil {
		return err
	}
	err := a.withLock(func() error {
		m, err := store.LoadMeta(a.Paths)
		if err != nil {
			return err
		}
		acc := m.Accounts[oldName]
		if acc == nil {
			return fmt.Errorf("%w: %s", core.ErrAccountNotFound, oldName)
		}
		if _, exists := m.Accounts[newName]; exists {
			return fmt.Errorf("account %q already exists", newName)
		}
		acc.Alias = newName
		acc.UpdatedAt = a.now().UTC().Format(time.RFC3339)
		m.Accounts[newName] = acc
		delete(m.Accounts, oldName)
		for i, n := range m.Order {
			if n == oldName {
				m.Order[i] = newName
			}
		}
		if m.LastSwitch != nil && m.LastSwitch.Account == oldName {
			m.LastSwitch.Account = newName
		}
		if err := store.SaveMeta(a.Paths, m); err != nil {
			return err
		}
		if h, _ := store.LoadHold(a.Paths); h != nil && h.Account == oldName {
			h.Account = newName
			_ = store.SaveHold(a.Paths, h)
		}
		if st, err := store.LoadState(a.Paths); err == nil {
			if ts, ok := st.Low[oldName]; ok {
				delete(st.Low, oldName)
				st.Low[newName] = ts
				_ = store.SaveState(a.Paths, st)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	a.audit("rename", newName, "ok", oldName, nil)
	a.out("renamed %s → %s", oldName, newName)
	return nil
}

func (a *App) SetOrder(names []string) error {
	return a.withLock(func() error {
		m, err := store.LoadMeta(a.Paths)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		var order []string
		for _, n := range names {
			if m.Accounts[n] == nil {
				return fmt.Errorf("%w: %s", core.ErrAccountNotFound, n)
			}
			if !seen[n] {
				seen[n] = true
				order = append(order, n)
			}
		}
		for _, n := range m.Order {
			if !seen[n] && m.Accounts[n] != nil {
				seen[n] = true
				order = append(order, n)
			}
		}
		m.Order = order
		return store.SaveMeta(a.Paths, m)
	})
}

func (a *App) MoveAccount(name string, pos int) error {
	return a.withLock(func() error {
		m, err := store.LoadMeta(a.Paths)
		if err != nil {
			return err
		}
		if m.Accounts[name] == nil {
			return fmt.Errorf("%w: %s", core.ErrAccountNotFound, name)
		}
		var order []string
		for _, n := range m.Order {
			if n != name {
				order = append(order, n)
			}
		}
		if pos < 1 {
			pos = 1
		}
		if pos > len(order)+1 {
			pos = len(order) + 1
		}
		idx := pos - 1
		order = append(order, "")
		copy(order[idx+1:], order[idx:])
		order[idx] = name
		m.Order = order
		return store.SaveMeta(a.Paths, m)
	})
}

// UpdateSettings applies fn to the stored settings under the state lock.
func (a *App) UpdateSettings(fn func(*core.Settings)) (core.Settings, error) {
	var s core.Settings
	err := a.withLock(func() error {
		var err error
		s, err = store.LoadSettings(a.Paths)
		if err != nil {
			return err
		}
		fn(&s)
		s.Normalize()
		return store.SaveSettings(a.Paths, s)
	})
	return s, err
}

func (a *App) Hold(account string, hours *float64) error {
	m, err := store.LoadMeta(a.Paths)
	if err != nil {
		return err
	}
	if account == "" {
		account = a.currentName(m)
	}
	if account == "" || m.Accounts[account] == nil {
		return core.ErrAccountNotFound
	}
	s, err := store.LoadSettings(a.Paths)
	if err != nil {
		return err
	}
	h := s.HoldHours
	if hours != nil {
		h = *hours
	}
	if math.IsNaN(h) || h < 0 || h > maxHoldHours {
		return fmt.Errorf("hold hours must be between 0 and %d", maxHoldHours)
	}
	until := a.now().Add(time.Duration(h * float64(time.Hour))).UTC().Format(time.RFC3339)
	if err := store.SaveHold(a.Paths, &core.Hold{Account: account, Until: until}); err != nil {
		return err
	}
	a.audit("hold", account, "ok", until, nil)
	a.out("holding %s until %s", account, until)
	return nil
}

func (a *App) Resume() error {
	if err := store.ClearHold(a.Paths); err != nil {
		return err
	}
	a.out("hold cleared")
	return nil
}

func (a *App) ShowOrder() error {
	m, err := store.LoadMeta(a.Paths)
	if err != nil {
		return err
	}
	cur := a.currentName(m)
	for i, n := range m.Order {
		acc := m.Accounts[n]
		mark := " "
		if n == cur {
			mark = "*"
		}
		email := ""
		if acc != nil {
			email = acc.Email
		}
		a.out("%s %d. %-16s %s", mark, i+1, n, email)
	}
	return nil
}

func (a *App) GuardStatus() (bool, bool, error) {
	s, err := store.LoadSettings(a.Paths)
	if err != nil {
		return false, false, err
	}
	_, statErr := os.Stat(a.Paths.GuardMarker)
	return s.Guard, statErr == nil, nil
}

func (a *App) SetGuard(on bool) error {
	if _, err := a.UpdateSettings(func(s *core.Settings) { s.Guard = on }); err != nil {
		return err
	}
	a.audit("guard", "", "ok", fmt.Sprintf("%v", on), nil)
	a.out("guard %v", map[bool]string{true: "enabled", false: "disabled"}[on])
	return nil
}
