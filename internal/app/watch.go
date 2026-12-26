package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/tobony/agy-slot/internal/core"
	"github.com/tobony/agy-slot/internal/store"
)

type WatchOptions struct {
	Once         bool
	IntervalMin  int
	ThresholdPct int
	Auto         *bool
}

func (a *App) Watch(ctx context.Context, opts WatchOptions) error {
	s, err := store.LoadSettings(a.Paths)
	if err != nil {
		return err
	}
	interval := s.IntervalMin
	if opts.IntervalMin > 0 {
		interval = opts.IntervalMin
	}
	if interval < 1 {
		interval = 1
	}
	a.out("watch: every %d min, threshold %d%%, scope %s, auto=%v", interval, firstInt(opts.ThresholdPct, s.ThresholdPct), s.Scope, autoValue(opts.Auto, s.AutoSwitch))
	if opts.Once {
		return a.WatchOnce(ctx, opts)
	}
	for {
		if err := a.WatchOnce(ctx, opts); err != nil {
			a.errf("watch: %v", err)
		}
		timer := time.NewTimer(time.Duration(interval) * time.Minute)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

func firstInt(v, fallback int) int {
	if v > 0 {
		return v
	}
	return fallback
}

func autoValue(p *bool, fallback bool) bool {
	if p != nil {
		return *p
	}
	return fallback
}

func (a *App) WatchOnce(ctx context.Context, opts WatchOptions) error {
	s, err := store.LoadSettings(a.Paths)
	if err != nil {
		return err
	}
	if opts.ThresholdPct > 0 {
		s.ThresholdPct = opts.ThresholdPct
	}
	if opts.Auto != nil {
		s.AutoSwitch = *opts.Auto
	}
	s.Normalize()

	if s.Guard {
		if _, err := os.Stat(a.Paths.GuardMarker); err == nil {
			if err := os.Remove(a.Paths.GuardMarker); err == nil {
				a.audit("guard", "", "ok", "removed antigravity-keyring-unavailable marker", nil)
			}
		}
	}

	m, err := store.LoadMeta(a.Paths)
	if err != nil {
		return err
	}
	cur := a.currentName(m)
	if cur == "" {
		return core.ErrNoActiveAccount
	}
	st, err := store.LoadState(a.Paths)
	if err != nil {
		return err
	}

	hold, _ := a.activeHold()
	rows, err := a.Usage()
	if err != nil {
		if errors.Is(err, core.ErrAuthExpired) {
			_ = a.setExpired(cur, true)
			if s.Notify {
				a.notify("agy-slot: login expired", fmt.Sprintf("%s needs a new login: agy-slot login %s", cur, cur))
			}
			if s.AutoSwitch {
				if nxt := a.pickNext(m, st, cur); nxt != "" {
					return a.Use(nxt, UseOptions{RestartApp: s.RestartDesktopApp, StartGuardian: true})
				}
			}
			return nil
		}
		return err
	}
	_ = a.setExpired(cur, false)

	low := core.IsLow(rows, s.ThresholdPct, s.Scope)
	if len(low) == 0 {
		delete(st.Low, cur)
		st.Notified = ""
		_ = store.SaveState(a.Paths, st)
		return nil
	}

	until := a.now().Add(5 * time.Hour)
	for _, r := range low {
		if r.Reset != nil && r.Reset.After(until) {
			until = *r.Reset
		}
	}
	st.Low[cur] = until.UTC().Format(time.RFC3339)

	// Recheck accounts whose recorded reset time has passed.
	for n, ts := range st.Low {
		t, err := time.Parse(time.RFC3339, ts)
		if err != nil || t.After(a.now()) {
			continue
		}
		res := a.probeUsage(n, m)
		if res.Error == "" && len(core.IsLow(res.Rows, s.ThresholdPct, s.Scope)) == 0 {
			delete(st.Low, n)
		} else if res.Rows != nil {
			next := a.now().Add(5 * time.Hour)
			for _, r := range core.IsLow(res.Rows, s.ThresholdPct, s.Scope) {
				if r.Reset != nil && r.Reset.After(next) {
					next = *r.Reset
				}
			}
			st.Low[n] = next.UTC().Format(time.RFC3339)
		}
	}
	_ = store.SaveState(a.Paths, st)

	return a.handleLow(ctx, s, m, st, cur, low, hold)
}

func (a *App) handleLow(ctx context.Context, s core.Settings, m *core.Meta, st *core.State, cur string, low []core.UsageRow, hold *core.Hold) error {
	body := formatLow(low)
	key := cur + "|" + body
	if hold != nil && hold.Account == cur {
		a.out("quota low: %s (hold active)", cur)
		if st.Notified != key {
			st.Notified = key
			_ = store.SaveState(a.Paths, st)
			if s.Notify {
				a.notify("agy-slot: quota low (held)", fmt.Sprintf("%s\n%s\nhold active; auto-switch paused", cur, body))
			}
		}
		return nil
	}
	if !s.AutoSwitch {
		a.out("quota low: %s (auto-switch off)", cur)
		if st.Notified != key {
			st.Notified = key
			_ = store.SaveState(a.Paths, st)
			if s.Notify {
				a.notify("agy-slot: quota low", fmt.Sprintf("%s\n%s\nauto-switch is off", cur, body))
			}
		}
		return nil
	}
	nxt := a.pickNext(m, st, cur)
	if nxt == "" {
		a.out("quota low: %s (no available account)", cur)
		if st.Notified != key {
			st.Notified = key
			_ = store.SaveState(a.Paths, st)
			if s.Notify {
				a.notify("agy-slot: no available account", body)
			}
		}
		return nil
	}
	if a.recentSwitches() >= s.MaxSwitchesPerHour {
		if st.Notified != key {
			st.Notified = key
			_ = store.SaveState(a.Paths, st)
			a.notify("agy-slot: switch rate limited", fmt.Sprintf("%s\nwould switch to %s", body, nxt))
		}
		return nil
	}
	a.out("quota low: %s → auto-switch to %s", cur, nxt)
	if s.Notify {
		a.notify("agy-slot: quota low → switching", fmt.Sprintf("%s\nswitching to %s", body, nxt))
	}
	// Consult the current meta again in case the account list changed.
	if m.Accounts[nxt] == nil {
		return nil
	}
	err := a.Use(nxt, UseOptions{RestartApp: s.RestartDesktopApp, StartGuardian: true})
	if err != nil {
		st.Notified = ""
		_ = store.SaveState(a.Paths, st)
		return err
	}
	st.Notified = ""
	_ = store.SaveState(a.Paths, st)
	return nil
}

func formatLow(rows []core.UsageRow) string {
	var parts []string
	for _, r := range rows {
		reset := "-"
		if r.Reset != nil {
			reset = r.Reset.Local().Format("01-02 15:04")
		}
		parts = append(parts, fmt.Sprintf("%s / %s: %d%% reset %s", r.Category, r.Label, r.Remaining, reset))
	}
	return strings.Join(parts, "\n")
}

func (a *App) pickNext(m *core.Meta, st *core.State, cur string) string {
	if len(m.Order) < 2 {
		return ""
	}
	idx := -1
	for i, n := range m.Order {
		if n == cur {
			idx = i
			break
		}
	}
	for step := 1; step <= len(m.Order); step++ {
		n := m.Order[(idx+step)%len(m.Order)]
		if n == cur {
			continue
		}
		acc := m.Accounts[n]
		if acc == nil || acc.ExpiredAt != "" {
			continue
		}
		if ts, ok := st.Low[n]; ok {
			if t, err := time.Parse(time.RFC3339, ts); err == nil && t.After(a.now()) {
				continue
			}
		}
		return n
	}
	return ""
}

func (a *App) recentSwitches() int {
	events, err := store.ReadAudit(a.Paths, 200)
	if err != nil {
		return 0
	}
	cutoff := a.now().Add(-time.Hour)
	n := 0
	for _, ev := range events {
		if ev.Action != "switch" || ev.Result != "ok" {
			continue
		}
		t, err := time.Parse(time.RFC3339, ev.Time)
		if err == nil && t.After(cutoff) {
			n++
		}
	}
	return n
}

func (a *App) notify(title, body string) {
	if a.Notifier != nil {
		_ = a.Notifier.Notify(title, body)
	}
}
