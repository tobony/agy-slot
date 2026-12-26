package store

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/tobony/agy-slot/internal/core"
)

func TestAtomicWriteAndMeta(t *testing.T) {
	p := Paths{Home: t.TempDir()}
	p.DataDir = filepath.Join(p.Home, "data")
	m := core.NewMeta()
	m.Order = []string{"a"}
	m.Accounts["a"] = &core.Account{Alias: "a", Email: "a@example.com"}
	if err := SaveMeta(p, m); err != nil {
		t.Fatal(err)
	}
	got, err := LoadMeta(p)
	if err != nil || len(got.Order) != 1 || got.Accounts["a"].Email != "a@example.com" {
		t.Fatalf("got %+v err=%v", got, err)
	}
	st, err := os.Stat(p.AccountsPath())
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o", st.Mode().Perm())
	}
	if err := AppendAudit(p, core.AuditEvent{Action: "test", Result: "ok"}); err != nil {
		t.Fatal(err)
	}
	events, err := ReadAudit(p, 10)
	if err != nil || len(events) != 1 || events[0].Action != "test" {
		t.Fatalf("events %+v err=%v", events, err)
	}
}

func testPaths(t *testing.T) Paths {
	t.Helper()
	home := t.TempDir()
	return Paths{Home: home, DataDir: filepath.Join(home, "data")}
}
