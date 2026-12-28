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
	Once        bool
	IntervalMin int
	// Threshold overrides threshold_pct for this run; nil keeps the setting
	// (0 is a meaningful value, so a plain int cannot express "unset").
	Threshold *int
	Auto      *bool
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
	threshold := s.ThresholdPct
	if opts.Threshold != nil {
		threshold = *opts.Threshold
	}
	a.out("watch: every %d min, threshold %d%%, scope %s, auto=%v", interval, threshold, s.Scope, autoValue(opts.Auto, s.AutoSwitch))
	if opts.Once {
		return a.WatchOnce(ctx, opts)
	}
	for {
		if err := a.WatchOnce(ctx, opts); err != nil && ctx.Err() == nil {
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

func autoValue(p *bool, fallback bool) bool {
	if p != nil {
		return *p
	}
	return fallback
}

// maxLowBlock caps how long a low-quota mark keeps an account out of
// rotation, so a bogus reset time from agy cannot sideline it indefinitely.
const maxLowBlock = 8 * 24 * time.Hour

func (a *App) lowUntil(low []core.UsageRow) time.Time {
	now := a.now()
	until := now.Add(5 * time.Hour)
	for _, r := range low {
		if r.Reset != nil && r.Reset.After(until) {
			until = *r.Reset
		}
	}
	if limit := now.Add(maxLowBlock); until.After(limit) {
		until = limit
	}
	return until
}

func (a *App) WatchOnce(ctx context.Context, opts WatchOptions) error {
	s, err := store.LoadSettings(a.Paths)
	if err != nil {
		return err
	}
	if opts.Threshold != nil {
		s.ThresholdPct = *opts.Threshold
	}
	if opts.Auto != nil {
		s.AutoSwitch = *opts.Auto
	}
	s.Normalize()

	if s.Guard {
		if _, err := os.Lstat(a.Paths.GuardMarker); err == nil {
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
	// A hold file that cannot be read is treated as an active hold: the
	// user may have pinned this account, so do not switch on a guess.
	hold, holdErr := a.activeHold()
	if holdErr != nil {
		hold = &core.Hold{Account: cur}
		a.errf("watch: hold state unreadable (%v); treating %s as held", holdErr, cur)
	}

	rows, err := a.usage(ctx)
	if err != nil {
		if !errors.Is(err, core.ErrAuthExpired) {
			// Unknown output, timeout, or missing agy: fail safe, no switch.
			return err
		}
		_ = a.setExpired(cur, true)
		key := cur + "|expired"
		if s.Notify && !strings.HasPrefix(st.Notified, key+"|") {
			a.notify("agy-slot: login expired", fmt.Sprintf("%s needs a new login: sign in with agy, then run agy-slot save %s", cur, cur))
		}
		return a.autoSwitch(s, st, cur, key, "login expired", hold)
	}
	_ = a.setExpired(cur, false)

	low := core.IsLow(rows, s.ThresholdPct, s.Scope)
	if len(low) == 0 {
		if _, was := st.Low[cur]; was || st.Notified != "" {
			delete(st.Low, cur)
			st.Notified = ""
			return store.SaveState(a.Paths, st)
		}
		return nil
	}
	st.Low[cur] = a.lowUntil(low).UTC().Format(time.RFC3339)

	// Recheck other accounts whose recorded reset time has passed.
	for n, ts := range st.Low {
		if n == cur {
			continue
		}
		if m.Accounts[n] == nil {
			delete(st.Low, n)
			continue
		}
		t, err := time.Parse(time.RFC3339, ts)
		if err == nil && t.After(a.now()) {
			continue
		}
		res := a.probeUsage(ctx, n, m)
		if res.Error != "" {
			// Unknown state: keep it out of rotation and retry next hour.
			st.Low[n] = a.now().Add(time.Hour).UTC().Format(time.RFC3339)
			continue
		}
		if stillLow := core.IsLow(res.Rows, s.ThresholdPct, s.Scope); len(stillLow) > 0 {
			st.Low[n] = a.lowUntil(stillLow).UTC().Format(time.RFC3339)
		} else {
			delete(st.Low, n)
		}
	}
	if err := store.SaveState(a.Paths, st); err != nil {
		return err
	}
	body := formatLow(low)
	return a.autoSwitch(s, st, cur, cur+"|"+body, body, hold)
}

// autoSwitch is the single gate every automatic switch passes through. In
// order it enforces: an active hold, the auto_switch opt-in, an eligible
// target, and the hourly rate limit. Any doubt resolves to "do not switch".
func (a *App) autoSwitch(s core.Settings, st *core.State, cur, key, body string, hold *core.Hold) error {
	// notifyOnce reports a condition a single time until it changes.
	notifyOnce := func(title, text string) {
		if st.Notified == key+"|"+title {
			return
		}
		st.Notified = key + "|" + title
		_ = store.SaveState(a.Paths, st)
		if s.Notify {
			a.notify(title, text)
		}
	}
	if hold != nil && hold.Account == cur {
		a.out("watch: %s: %s (hold active; not switching)", cur, oneLine(body))
		notifyOnce("agy-slot: quota low (held)", fmt.Sprintf("%s\n%s\nhold active; auto-switch paused", cur, body))
		return nil
	}
	if !s.AutoSwitch {
		a.out("watch: %s: %s (auto-switch off)", cur, oneLine(body))
		notifyOnce("agy-slot: quota low", fmt.Sprintf("%s\n%s\nauto-switch is off", cur, body))
		return nil
	}
	// Decide on fresh metadata: the account list may have changed while the
	// usage probes ran.
	m, err := store.LoadMeta(a.Paths)
	if err != nil {
		return err
	}
	if a.currentName(m) != cur {
		// The login changed underneath us; re-evaluate on the next tick.
		return nil
	}
	nxt := a.pickNext(m, st, cur)
	if nxt == "" {
		a.out("watch: %s: %s (no available account)", cur, oneLine(body))
		notifyOnce("agy-slot: no available account", body)
		return nil
	}
	now := a.now()
	recent, err := a.recentSwitches(st, now)
	if err != nil || recent >= s.MaxSwitchesPerHour {
		a.out("watch: %s: %s (switch rate limit reached; not switching)", cur, oneLine(body))
		notifyOnce("agy-slot: switch rate limited", fmt.Sprintf("%s\nwould switch to %s", body, nxt))
		return nil
	}
	// Record the attempt before acting. If it cannot be recorded the rate
	// limit cannot be trusted afterwards, so the switch is not made.
	st.AutoSwitches = append(pruneTimes(st.AutoSwitches, now.Add(-time.Hour)), now.UTC().Format(time.RFC3339))
	st.Notified = ""
	if err := store.SaveState(a.Paths, st); err != nil {
		return fmt.Errorf("cannot record auto-switch attempt; not switching: %w", err)
	}
	a.out("watch: %s: %s → auto-switch to %s", cur, oneLine(body), nxt)
	if s.Notify {
		a.notify("agy-slot: switching account", fmt.Sprintf("%s\nswitching %s → %s", body, cur, nxt))
	}
	return a.Use(nxt, UseOptions{RestartApp: s.RestartDesktopApp, StartGuardian: true, ReloadRuntime: s.ReloadRuntime})
}

func oneLine(s string) string { return strings.ReplaceAll(s, "\n", "; ") }

func pruneTimes(in []string, cutoff time.Time) []string {
	var out []string
	for _, ts := range in {
		if t, err := time.Parse(time.RFC3339, ts); err == nil && t.After(cutoff) {
			out = append(out, ts)
		}
	}
	return out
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

// recentSwitches counts switches in the last hour from two independent
// records (the audit log and the watch state) and returns the larger, so
// losing or truncating either one cannot reset the rate limit. An unreadable
// audit log is an error, which callers treat as "limit reached".
func (a *App) recentSwitches(st *core.State, now time.Time) (int, error) {
	cutoff := now.Add(-time.Hour)
	fromState := len(pruneTimes(st.AutoSwitches, cutoff))
	events, err := store.ReadAudit(a.Paths, 500)
	if err != nil {
		return fromState, err
	}
	fromAudit := 0
	for _, ev := range events {
		if ev.Action != "switch" || ev.Result != "ok" {
			continue
		}
		if t, err := time.Parse(time.RFC3339, ev.Time); err == nil && t.After(cutoff) {
			fromAudit++
		}
	}
	return max(fromState, fromAudit), nil
}

func (a *App) notify(title, body string) {
	if a.Notifier != nil {
		_ = a.Notifier.Notify(title, body)
	}
}
