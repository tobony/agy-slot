//go:build !windows

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tobony/agy-slot/internal/core"
	"github.com/tobony/agy-slot/internal/platform"
	"github.com/tobony/agy-slot/internal/store"
)

// fakeAgy installs a shell script standing in for the official agy binary and
// runs it through the real ExecRunner. It records what it observed in $obs.
func fakeAgy(t *testing.T, a *App, p *store.Paths, body string) string {
	t.Helper()
	obs := filepath.Join(p.Home, "observed")
	script := "#!/bin/sh\nOBS='" + obs + "'\n" + body
	if err := os.WriteFile(p.AgyPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	a.Runner = platform.ExecRunner{}
	return obs
}

const probeBody = `
tok="$HOME/.gemini/antigravity-cli/antigravity-oauth-token"
{
  echo "args=$*"
  echo "home=$HOME"
  echo "force=$AGY_CLI_FORCE_FILE_TOKEN_STORAGE"
  echo "leak=$AGY_SLOT_TEST_SECRET_ENV"
  echo "mode=$(stat -c %a "$tok" 2>/dev/null || stat -f %Lp "$tok")"
  echo "dirmode=$(stat -c %a "$HOME" 2>/dev/null || stat -f %Lp "$HOME")"
  echo "token=$(cat "$tok")"
} >> "$OBS"
printf 'Gemini Models\tWeekly Limit Remaining\t42%%\t2026-12-31T10:00:00Z\n'
`

func observed(t *testing.T, path string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			out[k] = v
		}
	}
	return out
}

func TestProbeUsesIsolatedHomeAndCleansUp(t *testing.T) {
	a, _, p := setupAB(t) // a is live
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("AGY_SLOT_TEST_SECRET_ENV", "must-not-leak")
	obs := fakeAgy(t, a, p, probeBody)

	m, _ := store.LoadMeta(*p)
	res := a.probeUsage(t.Context(), "b", m)
	if res.Error != "" || len(res.Rows) != 1 || res.Rows[0].Remaining != 42 {
		t.Fatalf("%+v", res)
	}
	o := observed(t, obs)
	if o["args"] != "usage" || o["force"] != "1" {
		t.Fatalf("%v", o)
	}
	if o["leak"] != "" {
		t.Fatal("parent environment leaked into the probe")
	}
	if o["mode"] != "600" || o["dirmode"] != "700" {
		t.Fatalf("probe token permissions: file=%s dir=%s", o["mode"], o["dirmode"])
	}
	if core.EmailFromToken(o["token"]) != "b@example.com" {
		t.Fatalf("probe saw the wrong account: %s", o["token"])
	}
	if !strings.HasPrefix(o["home"], p.DataDir) || o["home"] == p.Home {
		t.Fatalf("probe HOME not isolated: %s", o["home"])
	}
	// The plaintext token must be gone once the probe returns.
	if _, err := os.Stat(o["home"]); !os.IsNotExist(err) {
		t.Fatalf("probe directory left behind: %v", err)
	}
	entries, _ := os.ReadDir(p.DataDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), probePrefix) {
			t.Fatalf("leftover %s", e.Name())
		}
	}
}

func TestProbeSweepsStaleDirectories(t *testing.T) {
	a, _, p := setupAB(t)
	t.Setenv("XDG_RUNTIME_DIR", "")
	stale := filepath.Join(p.DataDir, probePrefix+"stale")
	fresh := filepath.Join(p.DataDir, probePrefix+"fresh")
	for _, d := range []string{stale, fresh} {
		if err := os.MkdirAll(filepath.Join(d, ".gemini"), 0o700); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(d, ".gemini", "token"), []byte("plaintext"), 0o600)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	fakeAgy(t, a, p, probeBody)
	m, _ := store.LoadMeta(*p)
	_ = a.probeUsage(t.Context(), "b", m)
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("stale probe directory (plaintext token) not removed")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("a possibly in-use probe directory was removed")
	}
}

func TestProbeStoresRefreshedToken(t *testing.T) {
	a, _, p := setupAB(t)
	t.Setenv("XDG_RUNTIME_DIR", "")
	refreshed := tokv("b@example.com", "refreshed-by-probe")
	fakeAgy(t, a, p, `
printf '%s' '`+refreshed+`' > "$HOME/.gemini/antigravity-cli/antigravity-oauth-token"
printf 'Gemini Models\tWeekly Limit Remaining\t42%%\t-\n'
`)
	m, _ := store.LoadMeta(*p)
	if res := a.probeUsage(t.Context(), "b", m); res.Error != "" {
		t.Fatalf("%+v", res)
	}
	snap, err := a.loadSnapshot("b@example.com")
	if err != nil || snap.Token != refreshed {
		t.Fatalf("refreshed token not stored: %v", err)
	}
	// A probe that comes back with another identity's token is ignored.
	fakeAgy(t, a, p, `
printf '%s' '`+tok("evil@example.com")+`' > "$HOME/.gemini/antigravity-cli/antigravity-oauth-token"
printf 'Gemini Models\tWeekly Limit Remaining\t42%%\t-\n'
`)
	_ = a.probeUsage(t.Context(), "b", m)
	snap, _ = a.loadSnapshot("b@example.com")
	if snap.Token != refreshed {
		t.Fatal("snapshot replaced by a token for a different identity")
	}
}

func TestProbeReportsExpiredAndTimeout(t *testing.T) {
	a, _, p := setupAB(t)
	t.Setenv("XDG_RUNTIME_DIR", "")
	fakeAgy(t, a, p, "echo 'You are not logged in. Please sign in.' >&2\nexit 1\n")
	res, err := a.UsageAll()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if !r.AuthExpired {
			t.Fatalf("%+v", r)
		}
	}
	m, _ := store.LoadMeta(*p)
	if m.Accounts["a"].ExpiredAt == "" || m.Accounts["b"].ExpiredAt == "" {
		t.Fatal("expired accounts not marked")
	}
	// A healthy probe clears the mark again.
	fakeAgy(t, a, p, probeBody)
	if _, err := a.UsageAll(); err != nil {
		t.Fatal(err)
	}
	m, _ = store.LoadMeta(*p)
	if m.Accounts["a"].ExpiredAt != "" || m.Accounts["b"].ExpiredAt != "" {
		t.Fatal("expired mark not cleared")
	}
}

func TestRunAgyRequiresAbsolutePath(t *testing.T) {
	a, _, _ := setupAB(t)
	a.Runner = platform.ExecRunner{}
	a.Paths.AgyPath = "agy"
	if _, err := a.Usage(); err == nil || !strings.Contains(err.Error(), "not absolute") {
		t.Fatalf("relative agy path accepted: %v", err)
	}
}
