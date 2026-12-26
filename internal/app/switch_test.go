package app

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tobony/agy-slot/internal/core"
	"github.com/tobony/agy-slot/internal/platform"
	"github.com/tobony/agy-slot/internal/secret"
	"github.com/tobony/agy-slot/internal/store"
	"github.com/tobony/agy-slot/internal/vault"
)

// tokv is a token for email with a distinguishable access token.
func tokv(email, access string) string {
	return `{"id_token_email":"` + email + `","access_token":"` + access + `"}`
}

// setupAB saves accounts a and b and leaves a live.
func setupAB(t *testing.T) (*App, *fakeLive, *store.Paths) {
	t.Helper()
	a, live, p := newTestApp(t)
	for _, n := range []string{"a", "b"} {
		live.raw = tok(n + "@example.com")
		if err := a.SaveAccount(n); err != nil {
			t.Fatal(err)
		}
	}
	live.raw = tok("a@example.com")
	live.writes, live.clears = 0, 0
	return a, live, p
}

func liveEmail(l *fakeLive) string { return core.EmailFromToken(l.raw) }

func lastAudit(t *testing.T, p *store.Paths) core.AuditEvent {
	t.Helper()
	evs, err := store.ReadAudit(*p, 1)
	if err != nil || len(evs) != 1 {
		t.Fatalf("audit: %v %v", evs, err)
	}
	return evs[0]
}

func TestUseAbortsWhenLiveSlotUnreadable(t *testing.T) {
	a, live, _ := setupAB(t)
	live.readErr = errors.New("keyring is locked")
	err := a.Use("b", UseOptions{})
	if err == nil || !strings.Contains(err.Error(), "keyring is locked") {
		t.Fatalf("err=%v", err)
	}
	// The dangerous outcome: treating the read error as "no login" and
	// clearing or overwriting the slot.
	if live.writes != 0 || live.clears != 0 {
		t.Fatalf("live slot touched: writes=%d clears=%d", live.writes, live.clears)
	}
	live.readErr = nil
	if liveEmail(live) != "a@example.com" {
		t.Fatalf("login lost: %q", live.raw)
	}
}

func TestUseWriteFailureRollsBack(t *testing.T) {
	a, live, p := setupAB(t)
	live.failWrites = 1
	err := a.Use("b", UseOptions{})
	if err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("err=%v", err)
	}
	if liveEmail(live) != "a@example.com" {
		t.Fatalf("not rolled back: %q", live.raw)
	}
	if ev := lastAudit(t, p); ev.Action != "switch" || ev.Result != "fail" || !strings.Contains(ev.Reason, "rolled back") {
		t.Fatalf("audit: %+v", ev)
	}
	m, _ := store.LoadMeta(*p)
	if m.LastSwitch != nil {
		t.Fatalf("failed switch recorded as last switch: %+v", m.LastSwitch)
	}
}

func TestUseReportsRollbackFailure(t *testing.T) {
	a, live, p := setupAB(t)
	live.corruptWrite = true                  // target write lands as the wrong identity
	live.failWrites = 0                       //
	a.Live = &failAfter{fakeLive: live, n: 1} // every write after the first fails
	err := a.Use("b", UseOptions{})
	if err == nil || !strings.Contains(err.Error(), "ROLLBACK FAILED") {
		t.Fatalf("rollback failure not surfaced: %v", err)
	}
	if !strings.Contains(err.Error(), "agy-slot use a") {
		t.Fatalf("no recovery hint: %v", err)
	}
	if ev := lastAudit(t, p); !strings.Contains(ev.Reason, "ROLLBACK FAILED") {
		t.Fatalf("audit: %+v", ev)
	}
	// The previous account is still recoverable from the vault.
	a.Live = live
	live.raw = ""
	if err := a.Use("a", UseOptions{}); err != nil || liveEmail(live) != "a@example.com" {
		t.Fatalf("recovery failed: %v %q", err, live.raw)
	}
}

// failAfter lets the first n writes through and fails the rest.
type failAfter struct {
	*fakeLive
	n int
}

func (f *failAfter) Write(raw string) error {
	if f.n <= 0 {
		return errors.New("keyring went away")
	}
	f.n--
	return f.fakeLive.Write(raw)
}

func TestUseVerifiesFullTokenNotJustEmail(t *testing.T) {
	a, live, _ := setupAB(t)
	live.garbleWrite = true // right email, different token
	err := a.Use("b", UseOptions{})
	if err == nil || !strings.Contains(err.Error(), "token verification failed") {
		t.Fatalf("err=%v", err)
	}
	if live.raw != tok("a@example.com") {
		t.Fatalf("not rolled back: %q", live.raw)
	}
}

func TestUseRefusesTamperedSnapshotBeforeWriting(t *testing.T) {
	a, live, _ := setupAB(t)
	// Snapshot labelled b but carrying another identity's token.
	snap, err := a.loadSnapshot("b@example.com")
	if err != nil {
		t.Fatal(err)
	}
	snap.Token = tok("evil@example.com")
	if err := a.storeSnapshot(snap); err != nil {
		t.Fatal(err)
	}
	err = a.Use("b", UseOptions{})
	if err == nil || !strings.Contains(err.Error(), "identity mismatch") {
		t.Fatalf("err=%v", err)
	}
	if live.writes != 0 {
		t.Fatal("live slot written with a mismatched snapshot")
	}
	// A whole snapshot swapped in from another account is refused too.
	raw, _ := a.Vault.Get(core.VaultKey("a@example.com"))
	if err := a.Vault.Put(core.VaultKey("b@example.com"), raw); err != nil {
		t.Fatal(err)
	}
	if err := a.Use("b", UseOptions{}); err == nil || live.writes != 0 {
		t.Fatalf("swapped snapshot accepted: %v", err)
	}
}

func TestUseRefusesToDiscardUnsavedLogin(t *testing.T) {
	a, live, _ := setupAB(t)
	live.raw = tok("unsaved@example.com")
	err := a.Use("b", UseOptions{})
	if err == nil || !strings.Contains(err.Error(), "not saved") {
		t.Fatalf("err=%v", err)
	}
	if liveEmail(live) != "unsaved@example.com" || live.writes != 0 {
		t.Fatalf("unsaved login overwritten: %q", live.raw)
	}
	if err := a.Use("b", UseOptions{DiscardCurrent: true}); err != nil {
		t.Fatal(err)
	}
	if liveEmail(live) != "b@example.com" {
		t.Fatalf("%q", live.raw)
	}
	// A failed switch from an unsaved login restores exactly that login.
	live.raw = tok("unsaved@example.com")
	live.corruptWrite = true
	if err := a.Use("a", UseOptions{DiscardCurrent: true}); err == nil {
		t.Fatal("expected failure")
	}
	if liveEmail(live) != "unsaved@example.com" {
		t.Fatalf("rollback lost the unsaved login: %q", live.raw)
	}
}

func TestUseFromEmptySlotRollsBackToEmpty(t *testing.T) {
	a, live, _ := setupAB(t)
	live.raw = ""
	live.corruptWrite = true
	if err := a.Use("b", UseOptions{}); err == nil {
		t.Fatal("expected failure")
	}
	if live.raw != "" {
		t.Fatalf("slot should be empty again: %q", live.raw)
	}
	if err := a.Use("b", UseOptions{}); err != nil || liveEmail(live) != "b@example.com" {
		t.Fatalf("%v %q", err, live.raw)
	}
}

func TestUsePreservesRefreshedTokenOfOutgoingAccount(t *testing.T) {
	a, live, _ := setupAB(t)
	refreshed := tokv("a@example.com", "refreshed-since-save")
	live.raw = refreshed
	if err := a.Use("b", UseOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := a.Use("a", UseOptions{}); err != nil {
		t.Fatal(err)
	}
	if live.raw != refreshed {
		t.Fatalf("refreshed token lost: %q", live.raw)
	}
}

// failingStore fails Set once armed.
type failingStore struct {
	*secret.MemStore
	fail bool
}

func (f *failingStore) Set(k, v string) error {
	if f.fail {
		return errors.New("vault backend unavailable")
	}
	return f.MemStore.Set(k, v)
}

func TestUseAbortsWhenCurrentLoginCannotBePreserved(t *testing.T) {
	a, live, p := setupAB(t)
	// Rebuild the vault over a store we can break, carrying the snapshots.
	fs := &failingStore{MemStore: secret.NewMemStore()}
	nv := vault.New(fs)
	for _, e := range []string{"a@example.com", "b@example.com"} {
		raw, err := a.Vault.Get(core.VaultKey(e))
		if err != nil {
			t.Fatal(err)
		}
		if err := nv.Put(core.VaultKey(e), raw); err != nil {
			t.Fatal(err)
		}
	}
	a.Vault = nv
	live.raw = tokv("a@example.com", "only-copy")
	fs.fail = true
	err := a.Use("b", UseOptions{})
	if err == nil || !strings.Contains(err.Error(), "cannot preserve") {
		t.Fatalf("err=%v", err)
	}
	if live.writes != 0 || live.raw != tokv("a@example.com", "only-copy") {
		t.Fatalf("switched although the only copy could not be saved: %q", live.raw)
	}
	if ev := lastAudit(t, p); ev.Result != "fail" {
		t.Fatalf("audit: %+v", ev)
	}
	// The old snapshot of a survived the failed write.
	fs.fail = false
	if _, err := a.loadSnapshot("a@example.com"); err != nil {
		t.Fatalf("old snapshot damaged: %v", err)
	}
}

func TestUseProcessChecks(t *testing.T) {
	a, live, p := setupAB(t)
	// Cannot list processes: fail closed.
	a.Proc = fakeProc{err: errors.New("ps missing")}
	if err := a.Use("b", UseOptions{}); err == nil || !strings.Contains(err.Error(), "not switching") {
		t.Fatalf("err=%v", err)
	}
	if live.writes != 0 {
		t.Fatal("switched without a process check")
	}
	// Desktop app running: refused without --restart-app.
	a.Proc = fakeProc{procs: []platform.Proc{{PID: 4242, Exe: p.AppPath, Args: []string{p.AppPath}, Cmdline: p.AppPath}}}
	if err := a.Use("b", UseOptions{}); err == nil || !strings.Contains(err.Error(), "--restart-app") {
		t.Fatalf("err=%v", err)
	}
	if live.writes != 0 || liveEmail(live) != "a@example.com" {
		t.Fatal("switched while the desktop app was running")
	}
}

func TestUseDryRunChangesNothing(t *testing.T) {
	a, live, p := setupAB(t)
	before := snapshotDir(t, p.DataDir)
	live.raw = tokv("a@example.com", "refreshed")
	if err := a.Use("b", UseOptions{DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if live.writes != 0 || live.clears != 0 {
		t.Fatal("dry-run wrote to the live slot")
	}
	after := snapshotDir(t, p.DataDir)
	if before != after {
		t.Fatalf("dry-run changed state:\n%s\n---\n%s", before, after)
	}
	if !strings.Contains(a.Out.(*bytes.Buffer).String(), "dry-run: no changes made") {
		t.Fatal("no dry-run notice")
	}
	if err := a.Use("missing", UseOptions{DryRun: true}); !errors.Is(err, core.ErrAccountNotFound) {
		t.Fatalf("err=%v", err)
	}
}

func snapshotDir(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		data, _ := os.ReadFile(path)
		b.WriteString(path + "=" + string(data) + "\n")
		return nil
	})
	return b.String()
}

func TestUseScopeFileSwitchAndRollback(t *testing.T) {
	a, live, p := newTestApp(t)
	write := func(s string) {
		if err := os.WriteFile(p.ScopeFile, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string {
		b, err := os.ReadFile(p.ScopeFile)
		if errors.Is(err, os.ErrNotExist) {
			return "<none>"
		}
		return string(b)
	}
	live.raw = tok("a@example.com")
	write("scope-a")
	if err := a.SaveAccount("a"); err != nil {
		t.Fatal(err)
	}
	live.raw = tok("b@example.com")
	_ = os.Remove(p.ScopeFile) // b has no scope file
	if err := a.SaveAccount("b"); err != nil {
		t.Fatal(err)
	}
	if err := a.Use("a", UseOptions{}); err != nil {
		t.Fatal(err)
	}
	if read() != "scope-a" {
		t.Fatalf("scope not applied: %q", read())
	}
	if err := a.Use("b", UseOptions{}); err != nil {
		t.Fatal(err)
	}
	if read() != "<none>" {
		t.Fatalf("scope should be removed for b: %q", read())
	}
	// Force a failure after the scope file was replaced (accounts.json
	// cannot be written): both the slot and the scope file roll back.
	if err := os.Remove(p.AccountsPath()); err != nil {
		t.Fatal(err)
	}
	m := core.NewMeta()
	m.Order = []string{"a", "b"}
	m.Accounts["a"] = &core.Account{Alias: "a", Email: "a@example.com"}
	m.Accounts["b"] = &core.Account{Alias: "b", Email: "b@example.com"}
	if err := store.SaveMeta(*p, m); err != nil {
		t.Fatal(err)
	}
	a.Live = &metaBreaker{fakeLive: live, path: p.AccountsPath()}
	err := a.Use("a", UseOptions{})
	if err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("err=%v", err)
	}
	if liveEmail(live) != "b@example.com" || read() != "<none>" {
		t.Fatalf("rollback incomplete: live=%q scope=%q", live.raw, read())
	}
}

// metaBreaker makes accounts.json unwritable once the target token has been
// written, to exercise the last rollback point.
type metaBreaker struct {
	*fakeLive
	path string
	done bool
}

func (m *metaBreaker) Write(raw string) error {
	if !m.done {
		m.done = true
		_ = os.Remove(m.path)
		_ = os.Mkdir(m.path, 0o700) // rename onto a directory fails
	}
	return m.fakeLive.Write(raw)
}

func TestUseExpiredAndUnknownAccounts(t *testing.T) {
	a, live, _ := setupAB(t)
	if err := a.setExpired("b", true); err != nil {
		t.Fatal(err)
	}
	err := a.Use("b", UseOptions{})
	if !errors.Is(err, core.ErrExpired) {
		t.Fatalf("err=%v", err)
	}
	if strings.Contains(err.Error(), "agy-slot login") {
		t.Fatalf("message points at a command that does not exist: %v", err)
	}
	if err := a.Use("nope", UseOptions{}); !errors.Is(err, core.ErrAccountNotFound) {
		t.Fatalf("err=%v", err)
	}
	if live.writes != 0 {
		t.Fatal("live slot touched")
	}
	if err := a.Use("a", UseOptions{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.Out.(*bytes.Buffer).String(), "already on a") {
		t.Fatal("expected already-on notice")
	}
}

func TestUseDoesNotClobberConcurrentMetadataChanges(t *testing.T) {
	a, live, p := setupAB(t)
	// Another process renames an account between this process's start and
	// its switch. The switch must work from the metadata it reads under the
	// lock, not from a stale copy.
	if err := a.RenameAccount("a", "work"); err != nil {
		t.Fatal(err)
	}
	if err := a.Use("b", UseOptions{}); err != nil {
		t.Fatal(err)
	}
	m, _ := store.LoadMeta(*p)
	if m.Accounts["work"] == nil || m.Accounts["a"] != nil {
		t.Fatalf("rename lost: %v", m.Order)
	}
	if m.LastSwitch == nil || m.LastSwitch.Account != "b" || m.LastSwitch.FromEmail != "a@example.com" {
		t.Fatalf("last switch: %+v", m.LastSwitch)
	}
	_ = live
}

func TestUseStartsGuardianOnlyForOldAgyProcesses(t *testing.T) {
	a, _, p := setupAB(t)
	var started []string
	a.SpawnGuardian = func(name string) error { started = append(started, name); return nil }
	if err := a.Use("b", UseOptions{StartGuardian: true}); err != nil {
		t.Fatal(err)
	}
	if len(started) != 0 {
		t.Fatal("guardian started with no old agy process")
	}
	a.Proc = fakeProc{procs: []platform.Proc{{PID: 777, Exe: p.AgyPath, Args: []string{p.AgyPath}, Cmdline: p.AgyPath}}}
	if err := a.Use("a", UseOptions{StartGuardian: true}); err != nil {
		t.Fatal(err)
	}
	if len(started) != 1 || started[0] != "a" {
		t.Fatalf("started=%v", started)
	}
	m, _ := store.LoadMeta(*p)
	if len(m.LastSwitch.OldAgyPIDs) != 1 || m.LastSwitch.OldAgyPIDs[0] != 777 || !m.LastSwitch.GuardianRun {
		t.Fatalf("%+v", m.LastSwitch)
	}
	// A guardian that fails to start is a warning, not a failed switch.
	a.SpawnGuardian = func(string) error { return errors.New("fork failed") }
	if err := a.Use("b", UseOptions{StartGuardian: true}); err != nil {
		t.Fatalf("switch failed because of the guardian: %v", err)
	}
	if !strings.Contains(a.Err.(*bytes.Buffer).String(), "guardian could not be started") {
		t.Fatal("no warning")
	}
}

// --- guardian ---

func guardianSetup(t *testing.T) (*App, *fakeLive, *store.Paths) {
	t.Helper()
	a, live, p := setupAB(t)
	live.raw = tok("c@example.com")
	if err := a.SaveAccount("c"); err != nil {
		t.Fatal(err)
	}
	live.raw = tok("a@example.com")
	a.Proc = fakeProc{procs: []platform.Proc{{PID: 555, Exe: p.AgyPath, Args: []string{p.AgyPath}, Cmdline: p.AgyPath}}}
	a.SpawnGuardian = func(string) error { return nil }
	a.PIDAlive = func(pid int) bool { return pid == 555 }
	if err := a.Use("b", UseOptions{StartGuardian: true}); err != nil { // a → b, old agy pid 555
		t.Fatal(err)
	}
	live.writes, live.clears = 0, 0
	return a, live, p
}

func TestGuardianReappliesAfterOldProcessOverwrite(t *testing.T) {
	a, live, p := guardianSetup(t)
	if keep, err := a.GuardianCheck("b"); !keep || err != nil || live.writes != 0 {
		t.Fatalf("steady state: keep=%v err=%v writes=%d", keep, err, live.writes)
	}
	// The old agy process refreshes and writes back the previous account.
	refreshed := tokv("a@example.com", "refreshed-by-old-process")
	live.raw = refreshed
	keep, err := a.GuardianCheck("b")
	if !keep || err != nil {
		t.Fatalf("keep=%v err=%v", keep, err)
	}
	if liveEmail(live) != "b@example.com" {
		t.Fatalf("target not re-applied: %q", live.raw)
	}
	if ev := lastAudit(t, p); ev.Action != "guardian_reapply" || ev.Result != "ok" {
		t.Fatalf("audit: %+v", ev)
	}
	// The refreshed token of the previous account was kept, not discarded.
	snap, err := a.loadSnapshot("a@example.com")
	if err != nil || snap.Token != refreshed {
		t.Fatalf("refreshed token lost: %v", err)
	}
}

func TestGuardianLeavesUserLoginsAlone(t *testing.T) {
	for name, token := range map[string]string{
		"unsaved account":     tok("stranger@example.com"),
		"other saved account": tok("c@example.com"),
		"unparseable token":   "not-json",
	} {
		a, live, _ := guardianSetup(t)
		live.raw = token
		keep, err := a.GuardianCheck("b")
		if keep || err != nil {
			t.Fatalf("%s: keep=%v err=%v", name, keep, err)
		}
		if live.raw != token || live.writes != 0 {
			t.Fatalf("%s: guardian overwrote a user login", name)
		}
	}
}

func TestGuardianExitConditions(t *testing.T) {
	// Signed out: never recreate the login.
	a, live, _ := guardianSetup(t)
	live.raw = ""
	if keep, err := a.GuardianCheck("b"); keep || err != nil || live.writes != 0 {
		t.Fatalf("signed out: keep=%v err=%v writes=%d", keep, err, live.writes)
	}
	// Old processes gone.
	a, live, _ = guardianSetup(t)
	a.PIDAlive = func(int) bool { return false }
	live.raw = tok("a@example.com")
	if keep, _ := a.GuardianCheck("b"); keep || live.writes != 0 {
		t.Fatal("guardian kept running without old processes")
	}
	// A newer switch through agy-slot supersedes this guardian.
	a, live, _ = guardianSetup(t)
	a.Proc = fakeProc{}
	if err := a.Use("c", UseOptions{}); err != nil {
		t.Fatal(err)
	}
	live.writes = 0
	if keep, _ := a.GuardianCheck("b"); keep || live.writes != 0 || liveEmail(live) != "c@example.com" {
		t.Fatalf("stale guardian acted after a newer switch: %q", live.raw)
	}
	// Account removed.
	a, live, _ = guardianSetup(t)
	if err := a.RemoveAccount("b"); err != nil {
		t.Fatal(err)
	}
	live.raw = tok("a@example.com")
	if keep, err := a.GuardianCheck("b"); keep || err != nil || live.writes != 0 {
		t.Fatalf("removed account: keep=%v err=%v", keep, err)
	}
	// Transient read error: do nothing, try again.
	a, live, _ = guardianSetup(t)
	live.readErr = errors.New("locked")
	if keep, err := a.GuardianCheck("b"); !keep || err != nil || live.writes != 0 {
		t.Fatalf("read error: keep=%v err=%v", keep, err)
	}
}

func TestGuardianRestoresOnFailedReapply(t *testing.T) {
	a, live, p := guardianSetup(t)
	overwritten := tokv("a@example.com", "from-old-process")
	live.raw = overwritten
	live.corruptWrite = true
	keep, err := a.GuardianCheck("b")
	if keep || err == nil {
		t.Fatalf("keep=%v err=%v", keep, err)
	}
	if live.raw != overwritten {
		t.Fatalf("slot not restored: %q", live.raw)
	}
	if ev := lastAudit(t, p); ev.Action != "guardian_reapply" || ev.Result != "fail" {
		t.Fatalf("audit: %+v", ev)
	}
}

func TestGuardianLegacyLastSwitchWithoutFromEmailDoesNothing(t *testing.T) {
	a, live, p := guardianSetup(t)
	m, _ := store.LoadMeta(*p)
	m.LastSwitch.FromEmail = ""
	if err := store.SaveMeta(*p, m); err != nil {
		t.Fatal(err)
	}
	live.raw = tok("a@example.com")
	if keep, err := a.GuardianCheck("b"); keep || err != nil || live.writes != 0 {
		t.Fatalf("keep=%v err=%v writes=%d", keep, err, live.writes)
	}
}

// --- accounts ---

func TestSaveAccountValidation(t *testing.T) {
	a, live, p := newTestApp(t)
	live.raw = tok("a@example.com")
	for _, bad := range []string{"", "-x", "a b", "a/b", "--yes"} {
		if err := a.SaveAccount(bad); err == nil {
			t.Fatalf("alias %q accepted", bad)
		}
	}
	live.raw = ""
	if err := a.SaveAccount("a"); !errors.Is(err, core.ErrNoActiveAccount) {
		t.Fatalf("err=%v", err)
	}
	live.raw = "not-json"
	if err := a.SaveAccount("a"); err == nil {
		t.Fatal("token without an email accepted")
	}
	live.readErr = errors.New("locked")
	if err := a.SaveAccount("a"); err == nil {
		t.Fatal("read error ignored")
	}
	live.readErr = nil
	live.raw = tok("a@example.com")
	if err := a.SaveAccount("a"); err != nil {
		t.Fatal(err)
	}
	// Re-saving the same account refreshes it and clears the expired mark.
	_ = a.setExpired("a", true)
	live.raw = tokv("a@example.com", "new")
	if err := a.SaveAccount("a"); err != nil {
		t.Fatal(err)
	}
	m, _ := store.LoadMeta(*p)
	if len(m.Order) != 1 || m.Accounts["a"].ExpiredAt != "" {
		t.Fatalf("%+v %+v", m.Order, m.Accounts["a"])
	}
	// An alias bound to another identity is not silently re-pointed.
	live.raw = tok("b@example.com")
	err := a.SaveAccount("a")
	if !errors.Is(err, core.ErrAccountExists) {
		t.Fatalf("alias re-pointed: %v", err)
	}
	if snap, err := a.loadSnapshot("a@example.com"); err != nil || snap.Token != tokv("a@example.com", "new") {
		t.Fatalf("original snapshot damaged: %v", err)
	}
}

func TestRemoveRenameOrderMove(t *testing.T) {
	a, live, p := setupAB(t)
	live.raw = tok("c@example.com")
	if err := a.SaveAccount("c"); err != nil {
		t.Fatal(err)
	}
	h := 2.0
	if err := a.Hold("b", &h); err != nil {
		t.Fatal(err)
	}
	if err := a.RenameAccount("b", "bee"); err != nil {
		t.Fatal(err)
	}
	if hold, _ := store.LoadHold(*p); hold == nil || hold.Account != "bee" {
		t.Fatalf("hold did not follow rename: %+v", hold)
	}
	if err := a.RenameAccount("bee", "a"); err == nil {
		t.Fatal("rename onto an existing alias accepted")
	}
	if err := a.RenameAccount("bee", "-bad"); err == nil {
		t.Fatal("invalid new alias accepted")
	}
	if err := a.RenameAccount("ghost", "x"); !errors.Is(err, core.ErrAccountNotFound) {
		t.Fatalf("err=%v", err)
	}
	if err := a.SetOrder([]string{"c", "c", "a"}); err != nil {
		t.Fatal(err)
	}
	m, _ := store.LoadMeta(*p)
	if strings.Join(m.Order, ",") != "c,a,bee" {
		t.Fatalf("order=%v", m.Order)
	}
	if err := a.SetOrder([]string{"ghost"}); !errors.Is(err, core.ErrAccountNotFound) {
		t.Fatalf("err=%v", err)
	}
	for pos, want := range map[int]string{-5: "bee,c,a", 99: "c,a,bee", 2: "c,bee,a"} {
		if err := a.MoveAccount("bee", pos); err != nil {
			t.Fatal(err)
		}
		m, _ = store.LoadMeta(*p)
		if strings.Join(m.Order, ",") != want {
			t.Fatalf("move %d: %v", pos, m.Order)
		}
	}
	if err := a.RemoveAccount("bee"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.loadSnapshot("b@example.com"); !errors.Is(err, vault.ErrNotFound) {
		t.Fatalf("snapshot not deleted: %v", err)
	}
	if hold, _ := store.LoadHold(*p); hold != nil {
		t.Fatalf("hold on a removed account kept: %+v", hold)
	}
	if err := a.RemoveAccount("bee"); !errors.Is(err, core.ErrAccountNotFound) {
		t.Fatalf("err=%v", err)
	}
}

func TestHoldValidation(t *testing.T) {
	a, _, p := setupAB(t)
	for _, bad := range []float64{-1, 721, 1e300} {
		v := bad
		if err := a.Hold("a", &v); err == nil {
			t.Fatalf("hold %g accepted", bad)
		}
	}
	if err := a.Hold("ghost", nil); !errors.Is(err, core.ErrAccountNotFound) {
		t.Fatalf("err=%v", err)
	}
	if err := a.Hold("", nil); err != nil { // defaults to current account and holdtime
		t.Fatal(err)
	}
	h, err := a.activeHold()
	if err != nil || h == nil || h.Account != "a" {
		t.Fatalf("%+v %v", h, err)
	}
	// Expired, implausibly distant, and malformed holds are dropped.
	for _, until := range []string{"2020-01-01T00:00:00Z", "2099-01-01T00:00:00Z", "garbage"} {
		_ = store.SaveHold(*p, &core.Hold{Account: "a", Until: until})
		if h, err := a.activeHold(); h != nil || err != nil {
			t.Fatalf("until=%s: %+v %v", until, h, err)
		}
	}
	if err := a.Resume(); err != nil {
		t.Fatal(err)
	}
}

// No test token may ever reach the metadata, audit, or log files.
func TestNoSecretsInStateFiles(t *testing.T) {
	a, live, p := newTestApp(t)
	const marker = "SECRETMARKER0123456789abcdefSECRETMARKER"
	for _, n := range []string{"a", "b"} {
		live.raw = tokv(n+"@example.com", marker)
		if err := a.SaveAccount(n); err != nil {
			t.Fatal(err)
		}
	}
	_ = a.Use("a", UseOptions{})
	live.corruptWrite = true
	_ = a.Use("b", UseOptions{})
	live.writeErr = errors.New("backend said: " + marker)
	_ = a.Use("b", UseOptions{})
	live.writeErr = nil
	_ = a.RemoveAccount("b")
	h := 1.0
	_ = a.Hold("a", &h)
	_, _ = a.Status(true)
	_ = a.Doctor()

	_ = filepath.Walk(p.Home, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(path)
		if bytes.Contains(b, []byte(marker)) {
			t.Errorf("secret found in %s", path)
		}
		return nil
	})
	if strings.Contains(a.Out.(*bytes.Buffer).String(), marker) {
		t.Error("secret printed to stdout")
	}
}
