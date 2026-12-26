package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tobony/agy-slot/internal/core"
	"github.com/tobony/agy-slot/internal/platform"
	"github.com/tobony/agy-slot/internal/store"
)

const (
	usageOK  = "Gemini Models\tWeekly Limit Remaining\t80%\t2026-12-31T10:00:00Z\n"
	usageLow = "Gemini Models\tWeekly Limit Remaining\t0%\t2026-12-26T13:00:00Z\n"
)

// watchSetup saves a and b, leaves a live, and enables auto-switch.
func watchSetup(t *testing.T, usage string, exit int) (*App, *fakeLive, *store.Paths) {
	t.Helper()
	a, live, p := setupAB(t)
	s, _ := store.LoadSettings(*p)
	s.AutoSwitch = true
	s.ThresholdPct = 5
	if err := store.SaveSettings(*p, s); err != nil {
		t.Fatal(err)
	}
	a.Runner = fakeRunner{usage: func(platform.Cmd) (string, int) { return usage, exit }}
	return a, live, p
}

func notifications(a *App) int { return a.Notifier.(*fakeNotifier).n }

func TestWatchDoesNotSwitchWhenHealthy(t *testing.T) {
	a, live, _ := watchSetup(t, usageOK, 0)
	if err := a.WatchOnce(context.Background(), WatchOptions{}); err != nil {
		t.Fatal(err)
	}
	if liveEmail(live) != "a@example.com" || live.writes != 0 {
		t.Fatal("switched on healthy quota")
	}
}

func TestWatchAutoSwitchIsOptIn(t *testing.T) {
	a, live, p := watchSetup(t, usageLow, 0)
	s, _ := store.LoadSettings(*p)
	s.AutoSwitch = false
	_ = store.SaveSettings(*p, s)
	for i := 0; i < 3; i++ {
		if err := a.WatchOnce(context.Background(), WatchOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if liveEmail(live) != "a@example.com" || live.writes != 0 {
		t.Fatal("switched although auto-switch is off")
	}
	if n := notifications(a); n != 1 {
		t.Fatalf("expected exactly one notification, got %d", n)
	}
	// --auto enables it for one run only.
	on := true
	if err := a.WatchOnce(context.Background(), WatchOptions{Auto: &on}); err != nil {
		t.Fatal(err)
	}
	if liveEmail(live) != "b@example.com" {
		t.Fatal("--auto did not switch")
	}
	if s, _ := store.LoadSettings(*p); s.AutoSwitch {
		t.Fatal("--auto was persisted")
	}
}

func TestWatchFailsSafeOnUnknownOutput(t *testing.T) {
	cases := map[string]struct {
		out  string
		exit int
	}{
		"format changed":          {"Gemini: 0 percent remaining\n", 0},
		"empty":                   {"", 0},
		"crash with usage table":  {usageLow, 1},
		"percent out of range":    {"Gemini Models\tWeekly\t-3%\t-\n", 0},
		"json instead of table":   {`{"remaining":0}`, 0},
		"network error":           {"error: could not reach server\n", 1},
		"scope label not present": {"Other Models\tWeekly\t0%\t-\n", 0},
	}
	for name, c := range cases {
		a, live, _ := watchSetup(t, c.out, c.exit)
		_ = a.WatchOnce(context.Background(), WatchOptions{})
		if liveEmail(live) != "a@example.com" || live.writes != 0 {
			t.Fatalf("%s: switched on output that was not understood", name)
		}
		m, _ := store.LoadMeta(a.Paths)
		if m.Accounts["a"].ExpiredAt != "" {
			t.Fatalf("%s: account marked expired", name)
		}
	}
}

func TestWatchRunnerErrorDoesNotSwitch(t *testing.T) {
	a, live, _ := watchSetup(t, usageLow, 0)
	a.Runner = errRunner{}
	if err := a.WatchOnce(context.Background(), WatchOptions{}); err == nil {
		t.Fatal("runner error swallowed")
	}
	if live.writes != 0 {
		t.Fatal("switched without usage data")
	}
}

type errRunner struct{}

func (errRunner) Run(context.Context, platform.Cmd) (platform.Result, error) {
	return platform.Result{}, errors.New("agy timed out after 2m0s")
}

// A usage table that merely mentions "login" is not an expired session.
func TestAuthHeuristicOnlyAppliesWithoutUsageRows(t *testing.T) {
	a, live, p := watchSetup(t, "", 0)
	a.Runner = resultRunner{platform.Result{
		Stdout: usageOK,
		Stderr: "tip: run `agy login --help` to manage your login\n",
	}}
	if err := a.WatchOnce(context.Background(), WatchOptions{}); err != nil {
		t.Fatal(err)
	}
	m, _ := store.LoadMeta(*p)
	if m.Accounts["a"].ExpiredAt != "" || live.writes != 0 {
		t.Fatal("healthy account treated as expired")
	}
	rows, err := interpretUsage(platform.Result{Stdout: "Please sign in again.\n", ExitCode: 1})
	if rows != nil || !errors.Is(err, core.ErrAuthExpired) {
		t.Fatalf("auth error not recognised: %v", err)
	}
}

type resultRunner struct{ res platform.Result }

func (r resultRunner) Run(context.Context, platform.Cmd) (platform.Result, error) { return r.res, nil }

func TestUsageErrorsAreRedacted(t *testing.T) {
	secret := "ya29.a0AfH6SMBxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
	_, err := interpretUsage(platform.Result{Stdout: "debug token=" + secret + "\n" + strings.Repeat("noise ", 500), ExitCode: 0})
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "\n") || len(err.Error()) > 400 {
		t.Fatalf("unsafe error text (%d bytes): %q", len(err.Error()), err.Error())
	}
}

func TestWatchRespectsHold(t *testing.T) {
	a, live, _ := watchSetup(t, usageLow, 0)
	h := 1.0
	if err := a.Hold("a", &h); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := a.WatchOnce(context.Background(), WatchOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if liveEmail(live) != "a@example.com" || live.writes != 0 {
		t.Fatal("switched away from a held account")
	}
	// A hold on a different account does not block.
	if err := a.Hold("b", &h); err != nil {
		t.Fatal(err)
	}
	if err := a.WatchOnce(context.Background(), WatchOptions{}); err != nil {
		t.Fatal(err)
	}
	if liveEmail(live) != "b@example.com" {
		t.Fatal("hold on another account blocked the switch")
	}
}

func TestWatchUnreadableHoldBlocksSwitch(t *testing.T) {
	a, live, p := watchSetup(t, usageLow, 0)
	if err := os.WriteFile(p.HoldPath(), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.WatchOnce(context.Background(), WatchOptions{}); err != nil {
		t.Fatal(err)
	}
	if live.writes != 0 {
		t.Fatal("switched although the hold state could not be read")
	}
}

func TestWatchExpiredLoginGoesThroughSameGates(t *testing.T) {
	expired := "Error: not logged in. Please sign in.\n"
	// Auto-switch off: mark expired, notify once, never switch.
	a, live, p := watchSetup(t, expired, 1)
	s, _ := store.LoadSettings(*p)
	s.AutoSwitch = false
	_ = store.SaveSettings(*p, s)
	for i := 0; i < 3; i++ {
		if err := a.WatchOnce(context.Background(), WatchOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	m, _ := store.LoadMeta(*p)
	if m.Accounts["a"].ExpiredAt == "" {
		t.Fatal("expired login not recorded")
	}
	if live.writes != 0 {
		t.Fatal("switched with auto-switch off")
	}
	if n := notifications(a); n < 1 || n > 2 {
		t.Fatalf("notifications=%d (should not repeat every tick)", n)
	}
	// Held: no switch even with auto-switch on.
	a, live, _ = watchSetup(t, expired, 1)
	h := 1.0
	_ = a.Hold("a", &h)
	if err := a.WatchOnce(context.Background(), WatchOptions{}); err != nil {
		t.Fatal(err)
	}
	if live.writes != 0 {
		t.Fatal("expired path ignored the hold")
	}
	// Rate limited: no switch.
	a, live, p = watchSetup(t, expired, 1)
	now := a.now().UTC()
	st := core.NewState()
	st.AutoSwitches = []string{now.Add(-10 * time.Minute).Format(time.RFC3339), now.Add(-20 * time.Minute).Format(time.RFC3339)}
	_ = store.SaveState(*p, st)
	if err := a.WatchOnce(context.Background(), WatchOptions{}); err != nil {
		t.Fatal(err)
	}
	if live.writes != 0 {
		t.Fatal("expired path ignored the rate limit")
	}
	// Otherwise it switches.
	a, live, _ = watchSetup(t, expired, 1)
	if err := a.WatchOnce(context.Background(), WatchOptions{}); err != nil {
		t.Fatal(err)
	}
	if liveEmail(live) != "b@example.com" {
		t.Fatal("expired login with auto-switch on should move to the next account")
	}
}

func TestWatchRateLimit(t *testing.T) {
	a, live, p := watchSetup(t, usageLow, 0)
	live.raw = tok("c@example.com")
	if err := a.SaveAccount("c"); err != nil {
		t.Fatal(err)
	}
	live.raw = tok("a@example.com")
	// Every account reports low, so each tick wants to switch again.
	// max_switches_per_hour defaults to 2.
	for i := 0; i < 6; i++ {
		_ = a.WatchOnce(context.Background(), WatchOptions{})
	}
	evs, _ := store.ReadAudit(*p, 0)
	switches := 0
	for _, ev := range evs {
		if ev.Action == "switch" && ev.Result == "ok" {
			switches++
		}
	}
	if switches != 2 {
		t.Fatalf("%d automatic switches in one hour, limit is 2", switches)
	}
	// Losing the audit log must not reset the limit.
	if err := os.Remove(p.AuditPath()); err != nil {
		t.Fatal(err)
	}
	before := live.raw
	_ = a.WatchOnce(context.Background(), WatchOptions{})
	if live.raw != before {
		t.Fatal("rate limit reset by deleting the audit log")
	}
	// Losing the watch state must not reset it either (the audit log counts).
	a2, live2, p2 := watchSetup(t, usageLow, 0)
	for i := 0; i < 2; i++ {
		a2.audit("switch", "x", "ok", "manual", nil)
	}
	_ = a2.WatchOnce(context.Background(), WatchOptions{})
	if live2.writes != 0 {
		t.Fatal("manual switches in the audit log were not counted")
	}
	_ = p2
	// After the hour has passed the limit clears.
	a.Clock = func() time.Time { return time.Date(2026, 12, 26, 14, 30, 0, 0, time.UTC) }
	st, _ := store.LoadState(*p)
	st.Low = map[string]string{}
	_ = store.SaveState(*p, st)
	before = live.raw
	_ = a.WatchOnce(context.Background(), WatchOptions{})
	if live.raw == before {
		t.Fatal("rate limit did not clear after an hour")
	}
}

func TestWatchUnreadableAuditLogBlocksSwitch(t *testing.T) {
	a, live, p := watchSetup(t, usageLow, 0)
	_ = os.Remove(p.AuditPath())
	if err := os.Mkdir(p.AuditPath(), 0o700); err != nil { // reading a directory fails
		t.Fatal(err)
	}
	_ = a.WatchOnce(context.Background(), WatchOptions{})
	if live.writes != 0 {
		t.Fatal("switched although the rate limit could not be evaluated")
	}
}

func TestWatchThresholdOverrideIncludingZero(t *testing.T) {
	three := "Gemini Models\tWeekly Limit Remaining\t3%\t2026-12-26T13:00:00Z\n"
	a, live, _ := watchSetup(t, three, 0) // setting is 5 → 3% is low
	zero := 0
	if err := a.WatchOnce(context.Background(), WatchOptions{Threshold: &zero}); err != nil {
		t.Fatal(err)
	}
	if live.writes != 0 {
		t.Fatal("--threshold 0 was ignored and the stored threshold used")
	}
	if err := a.WatchOnce(context.Background(), WatchOptions{}); err != nil {
		t.Fatal(err)
	}
	if liveEmail(live) != "b@example.com" {
		t.Fatal("stored threshold not applied")
	}
}

func TestWatchSkipsLowAndExpiredTargets(t *testing.T) {
	a, live, p := watchSetup(t, usageLow, 0)
	live.raw = tok("c@example.com")
	_ = a.SaveAccount("c")
	live.raw = tok("a@example.com")
	_ = a.setExpired("b", true)
	if err := a.WatchOnce(context.Background(), WatchOptions{}); err != nil {
		t.Fatal(err)
	}
	if liveEmail(live) != "c@example.com" {
		t.Fatalf("expected to skip expired b and land on c, got %q", live.raw)
	}
	// Now only expired/low accounts remain: stay put and say so.
	st, _ := store.LoadState(*p)
	if _, low := st.Low["a"]; !low {
		t.Fatalf("a not marked low: %+v", st.Low)
	}
	a.Clock = func() time.Time { return time.Date(2026, 12, 26, 12, 1, 0, 0, time.UTC) }
	writes := live.writes
	if err := a.WatchOnce(context.Background(), WatchOptions{}); err != nil {
		t.Fatal(err)
	}
	if live.writes != writes {
		t.Fatal("switched to an account known to be low or expired")
	}
	if !strings.Contains(a.Out.(*bytes.Buffer).String(), "no available account") {
		t.Fatal("no explanation printed")
	}
}

func TestWatchWithSingleAccountOrNoLogin(t *testing.T) {
	a, live, _ := newTestApp(t)
	live.raw = tok("a@example.com")
	_ = a.SaveAccount("a")
	a.Runner = fakeRunner{usage: func(platform.Cmd) (string, int) { return usageLow, 0 }}
	on := true
	if err := a.WatchOnce(context.Background(), WatchOptions{Auto: &on}); err != nil {
		t.Fatal(err)
	}
	if live.writes != 0 {
		t.Fatal("switched with a single account")
	}
	live.raw = tok("unsaved@example.com")
	if err := a.WatchOnce(context.Background(), WatchOptions{Auto: &on}); !errors.Is(err, core.ErrNoActiveAccount) {
		t.Fatalf("unsaved login: %v", err)
	}
	if live.writes != 0 {
		t.Fatal("watch replaced an unsaved login")
	}
}

func TestLowUntilIsCapped(t *testing.T) {
	a, _, _ := newTestApp(t)
	far := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	until := a.lowUntil([]core.UsageRow{{Reset: &far}})
	if until.After(a.now().Add(maxLowBlock)) {
		t.Fatalf("bogus reset time blocks the account until %s", until)
	}
	if got := a.lowUntil([]core.UsageRow{{}}); !got.Equal(a.now().Add(5 * time.Hour)) {
		t.Fatalf("default block: %s", got)
	}
}

func TestWatchLoopStopsOnCancel(t *testing.T) {
	a, _, _ := watchSetup(t, usageOK, 0)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Watch(ctx, WatchOptions{IntervalMin: 1}) }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watch loop did not stop on cancellation")
	}
}
