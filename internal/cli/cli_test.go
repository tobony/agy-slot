package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tobony/agy-slot/internal/app"
	"github.com/tobony/agy-slot/internal/platform"
	"github.com/tobony/agy-slot/internal/store"
)

func TestVersionAndHelpDoNotTouchDataDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("AGY_SLOT_HOME", home)
	t.Setenv("AGY_SLOT_DATA_DIR", "")
	t.Setenv("AGY_SLOT_BACKEND", "file")
	for _, args := range [][]string{{"version"}, {"--version"}, {"help"}, {"-h"}, {"--help"}, {}, {"use", "--help"}, {"watch", "-h"}, {"status", "-help"}, {"login", "--help"}, {"reload", "--help"}} {
		var out, errb bytes.Buffer
		if code := Run(args, &out, &errb); code != ExitOK {
			t.Fatalf("%v: code=%d err=%s", args, code, errb.String())
		}
		if !strings.Contains(out.String(), "agy-slot") {
			t.Fatalf("%v: out=%s", args, out.String())
		}
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Fatalf("help/version created state: %v", entries)
	}
}

// noProcs keeps the integration test independent of what runs on the host.
type noProcs struct{}

func (noProcs) List(context.Context) ([]platform.Proc, error) { return nil, nil }

// noService stands in for systemd/launchd so tests never query or change a
// real service.
type noService struct{}

func (noService) Kind() string { return "test" }
func (noService) Status() (platform.ServiceStatus, error) {
	return platform.ServiceStatus{Name: "test"}, nil
}
func (noService) On(string) error { return nil }
func (noService) Off() error      { return nil }
func (noService) Restart() error  { return nil }

// env points the CLI at a throwaway home with the file backend, so no real
// login, keyring, or service is touched.
type env struct {
	t     *testing.T
	home  string
	token string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	home := t.TempDir()
	t.Setenv("AGY_SLOT_HOME", home)
	t.Setenv("AGY_SLOT_DATA_DIR", "")
	t.Setenv("AGY_SLOT_BACKEND", "file")
	t.Setenv("AGY_SLOT_AGY", filepath.Join(home, "no-such-agy"))
	t.Setenv("AGY_SLOT_APP", filepath.Join(home, "no-such-app"))
	t.Setenv("AGY_SLOT_SCOPE", filepath.Join(home, "scope"))
	old := newApp
	newApp = func() (*app.App, error) {
		a, err := app.New(store.DefaultPaths(), "")
		if err == nil {
			a.Proc = noProcs{}
			a.Service = noService{}
			a.Notifier = nil
			a.SpawnGuardian = func(string) error { return nil }
		}
		return a, err
	}
	t.Cleanup(func() { newApp = old })
	return &env{t: t, home: home, token: filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token")}
}

func (e *env) login(email, access string) {
	e.t.Helper()
	if err := os.MkdirAll(filepath.Dir(e.token), 0o700); err != nil {
		e.t.Fatal(err)
	}
	tok := `{"id_token_email":"` + email + `","access_token":"` + access + `"}`
	if err := os.WriteFile(e.token, []byte(tok), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) live() string {
	b, _ := os.ReadFile(e.token)
	return string(b)
}

func (e *env) run(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := Run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func (e *env) ok(args ...string) string {
	e.t.Helper()
	code, out, errs := e.run(args...)
	if code != ExitOK {
		e.t.Fatalf("%v: exit %d\nstdout: %s\nstderr: %s", args, code, out, errs)
	}
	return out
}

func (e *env) fails(want int, args ...string) string {
	e.t.Helper()
	code, out, errs := e.run(args...)
	if code != want {
		e.t.Fatalf("%v: exit %d, want %d\nstdout: %s\nstderr: %s", args, code, want, out, errs)
	}
	return errs
}

func TestEndToEndWithFileBackend(t *testing.T) {
	e := newEnv(t)
	const secretA, secretB = "ACCESS-TOKEN-AAAAAAAAAAAAAAAAAAAAAAAA", "ACCESS-TOKEN-BBBBBBBBBBBBBBBBBBBBBBBB"

	if out := e.ok("list"); !strings.Contains(out, "no saved accounts") {
		t.Fatal(out)
	}
	e.fails(ExitError, "save", "work") // no login yet

	e.login("Work@Example.com", secretA)
	if out := e.ok("save", "work"); !strings.Contains(out, "work@example.com") {
		t.Fatal(out)
	}
	e.login("me@example.com", secretB)
	e.ok("save", "personal")

	var listed struct {
		Current  string
		Accounts []struct{ Alias, Email string }
	}
	if err := json.Unmarshal([]byte(e.ok("list", "--json")), &listed); err != nil {
		t.Fatal(err)
	}
	if listed.Current != "personal" || len(listed.Accounts) != 2 {
		t.Fatalf("%+v", listed)
	}

	// Dry run first, flags in either position.
	if out := e.ok("use", "--dry-run", "work"); !strings.Contains(out, "dry-run") || !strings.Contains(e.live(), secretB) {
		t.Fatalf("dry-run changed the login: %s", out)
	}
	e.ok("use", "work", "--hold", "2")
	if !strings.Contains(e.live(), secretA) {
		t.Fatal("live token is not work's")
	}
	if out := e.ok("status", "-q"); !strings.Contains(out, "current: work") || !strings.Contains(out, "hold: work") {
		t.Fatal(out)
	}
	e.ok("resume")
	if out := e.ok("next"); !strings.Contains(out, "switched to personal") {
		t.Fatal(out)
	}
	if out := e.ok("use", "personal"); !strings.Contains(out, "already on") {
		t.Fatal(out)
	}

	// An unsaved login is protected.
	e.login("third@example.com", "ACCESS-TOKEN-CCCCCCCCCCCCCCCCCCCCCCCC")
	if errs := e.fails(ExitError, "use", "work"); !strings.Contains(errs, "not saved") {
		t.Fatal(errs)
	}
	if !strings.Contains(e.live(), "third@example.com") {
		t.Fatal("unsaved login was replaced")
	}
	e.ok("use", "work", "--discard-current")

	e.ok("rename", "personal", "home")
	e.ok("move", "home", "1")
	if out := e.ok("order"); strings.Index(out, "home") > strings.Index(out, "work") {
		t.Fatal(out)
	}
	e.ok("threshold", "0")
	e.ok("interval", "15")
	e.ok("holdtime", "1.5")
	if out := e.ok("status", "-q", "--json"); !strings.Contains(out, `"threshold_pct": 0`) || !strings.Contains(out, `"interval_min": 15`) || !strings.Contains(out, `"auto_switch": false`) {
		t.Fatal(out)
	}
	e.ok("guard", "on")
	if out := e.ok("guard"); !strings.Contains(out, "guard=true") {
		t.Fatal(out)
	}
	if out := e.ok("audit", "-n", "50"); !strings.Contains(out, "switch") || !strings.Contains(out, "save") {
		t.Fatal(out)
	}

	e.fails(ExitUsage, "remove", "home") // needs --yes
	e.ok("remove", "home", "--yes")
	e.fails(ExitError, "use", "home")

	// Nothing under the home directory holds a token in the clear except the
	// live token file that agy itself owns in file mode.
	dataDir := filepath.Join(e.home, ".local", "share", "agy-slot")
	_ = filepath.Walk(e.home, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || path == e.token {
			return nil
		}
		b, _ := os.ReadFile(path)
		for _, s := range []string{secretA, secretB, "ACCESS-TOKEN-C"} {
			if bytes.Contains(b, []byte(s)) {
				t.Errorf("plaintext secret in %s", path)
			}
		}
		if runtime.GOOS != "windows" && strings.HasPrefix(path, dataDir) && info.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s has mode %o", path, info.Mode().Perm())
		}
		return nil
	})
	if runtime.GOOS != "windows" {
		st, err := os.Stat(dataDir)
		if err != nil || st.Mode().Perm() != 0o700 {
			t.Fatalf("data dir: %v %v", st, err)
		}
	}
}

func TestUsageErrorsExitTwoAndChangeNothing(t *testing.T) {
	e := newEnv(t)
	e.login("a@example.com", "x")
	e.ok("save", "a")
	e.login("b@example.com", "y")
	e.ok("save", "b")
	before := e.live()

	cases := [][]string{
		{"frobnicate"},
		{"save"},
		{"save", "a", "b"},
		{"save", "-bad"},
		{"use"},
		{"use", "a", "extra"},
		{"use", "a", "--bogus"},
		{"use", "a", "--hold"},
		{"use", "a", "--hold", "abc"},
		{"use", "a", "--hold", "-1"},
		{"use", "a", "--hold", "9999"},
		{"use", "a", "--hold", "NaN"},
		{"next", "extra"},
		{"hold", "1", "2"},
		{"hold", "soon"},
		{"hold", "1e400"},
		{"move", "a"},
		{"move", "a", "first"},
		{"move", "a", "0"},
		{"move", "a", "-1"},
		{"rename", "a"},
		{"remove"},
		{"remove", "a"},
		{"status", "extra"},
		{"list", "--bogus"},
		{"usage", "extra"},
		{"watch", "--interval", "0"},
		{"watch", "--interval", "abc"},
		{"watch", "--threshold", "100"},
		{"watch", "--threshold", "-1"},
		{"watch", "extra"},
		{"service", "explode"},
		{"service", "on", "extra"},
		{"guard", "maybe"},
		{"interval", "0"},
		{"interval", "5m"},
		{"interval", "1", "2"},
		{"threshold", "100"},
		{"threshold", "5abc"},
		{"holdtime", "-1"},
		{"holdtime", "inf"},
		{"audit", "-n", "0"},
		{"audit", "-n", "x"},
		{"resume", "now"},
	}
	for _, args := range cases {
		code, _, errs := e.run(args...)
		if code != ExitUsage {
			t.Errorf("%v: exit %d, want %d (stderr: %s)", args, code, ExitUsage, strings.TrimSpace(errs))
		}
		if strings.TrimSpace(errs) == "" {
			t.Errorf("%v: no message on stderr", args)
		}
	}
	if e.live() != before {
		t.Fatal("a rejected command line changed the live login")
	}
	if out := e.ok("status", "-q"); strings.Contains(out, "hold:") {
		t.Fatal("a rejected command line created a hold")
	}
	// Runtime failures are exit 1, distinct from usage errors.
	e.fails(ExitError, "use", "ghost")
	e.fails(ExitError, "rename", "ghost", "x")
	e.fails(ExitError, "hold", "--account", "ghost")
}

func TestInvalidBackendIsRejected(t *testing.T) {
	e := newEnv(t)
	t.Setenv("AGY_SLOT_BACKEND", "keyrnig")
	errs := e.fails(ExitError, "list")
	if !strings.Contains(errs, "AGY_SLOT_BACKEND") {
		t.Fatal(errs)
	}
	if entries, _ := os.ReadDir(e.home); len(entries) != 0 {
		t.Fatalf("state created despite an invalid backend: %v", entries)
	}
}

func TestDamagedMasterKeyStopsEverything(t *testing.T) {
	e := newEnv(t)
	e.login("a@example.com", "x")
	e.ok("save", "a")
	key := filepath.Join(e.home, ".local", "share", "agy-slot", "master.key")
	if err := os.WriteFile(key, []byte("truncated"), 0o600); err != nil {
		t.Fatal(err)
	}
	errs := e.fails(ExitError, "list")
	if !strings.Contains(errs, "master key") {
		t.Fatal(errs)
	}
	if b, _ := os.ReadFile(key); string(b) != "truncated" {
		t.Fatal("damaged master key was overwritten")
	}
}

func TestDoctorReportsFailuresWithExitOne(t *testing.T) {
	e := newEnv(t)
	e.login("a@example.com", "x")
	e.ok("save", "a")
	// agy binary is missing in this environment → doctor fails.
	code, out, _ := e.run("doctor")
	if code != ExitError || !strings.Contains(out, "agy binary") {
		t.Fatalf("code=%d out=%s", code, out)
	}
	var checks []map[string]string
	if err := json.Unmarshal([]byte(e.ok("doctor", "--json")), &checks); err != nil || len(checks) == 0 {
		t.Fatalf("doctor --json: %v", err)
	}
}

func TestParseFlex(t *testing.T) {
	mk := func() (*flag.FlagSet, *bool, *string) {
		fs := newFlag("t", nil)
		return fs, fs.Bool("dry-run", false, ""), fs.String("hold", "", "")
	}
	cases := []struct {
		args []string
		dry  bool
		hold string
		pos  string
		bad  bool
	}{
		{args: []string{"name", "--dry-run", "--hold", "2"}, dry: true, hold: "2", pos: "name"},
		{args: []string{"--hold=3", "name"}, hold: "3", pos: "name"},
		{args: []string{"-hold", "3", "-dry-run", "name"}, dry: true, hold: "3", pos: "name"},
		{args: []string{"--dry-run=false", "name"}, pos: "name"},
		{args: []string{"name", "-1"}, pos: "name,-1"},
		{args: []string{"name", "-2.5"}, pos: "name,-2.5"},
		{args: []string{"--", "--dry-run", "-x"}, pos: "--dry-run,-x"},
		{args: []string{"-"}, pos: "-"},
		{args: []string{"--hold", "--", "x"}, hold: "--", pos: "x"},
		{args: []string{"name", "--hold"}, bad: true},
		{args: []string{"--nope"}, bad: true},
		{args: []string{"--dry-run=maybe"}, bad: true},
		{args: nil},
	}
	for _, c := range cases {
		fs, dry, hold := mk()
		err := parseFlex(fs, c.args)
		if c.bad {
			if _, ok := err.(*usageError); !ok {
				t.Errorf("%v: want usage error, got %v", c.args, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%v: %v", c.args, err)
			continue
		}
		if *dry != c.dry || *hold != c.hold || strings.Join(fs.Args(), ",") != c.pos {
			t.Errorf("%v: dry=%v hold=%q pos=%v", c.args, *dry, *hold, fs.Args())
		}
	}
}
