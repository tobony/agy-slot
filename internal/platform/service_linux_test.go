//go:build linux

package platform

import (
	"strings"
	"testing"
)

func TestUnitFileQuoting(t *testing.T) {
	unit, err := UnitFile(`/home/u/my tools/100%/agy-slot "x" $HOME\`, map[string]string{
		"AGY_SLOT_BACKEND":  "file",
		"AGY_SLOT_DATA_DIR": "/srv/agy slot/%h",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `ExecStart="/home/u/my tools/100%%/agy-slot \"x\" $$HOME\\" watch`
	if !strings.Contains(unit, want+"\n") {
		t.Fatalf("ExecStart not quoted as expected:\n%s", unit)
	}
	if !strings.Contains(unit, `Environment="AGY_SLOT_BACKEND=file"`+"\n") ||
		!strings.Contains(unit, `Environment="AGY_SLOT_DATA_DIR=/srv/agy slot/%%h"`+"\n") {
		t.Fatalf("environment not propagated:\n%s", unit)
	}
	if strings.Index(unit, "AGY_SLOT_BACKEND") > strings.Index(unit, "AGY_SLOT_DATA_DIR") {
		t.Fatal("environment order is not deterministic")
	}
	for _, section := range []string{"[Unit]", "[Service]", "[Install]", "Restart=on-failure"} {
		if !strings.Contains(unit, section) {
			t.Fatalf("missing %s", section)
		}
	}
}

func TestUnitFileRejectsInjection(t *testing.T) {
	if _, err := UnitFile("/bin/agy-slot\nExecStartPre=/bin/evil", nil); err == nil {
		t.Fatal("newline in exe accepted")
	}
	if _, err := UnitFile("relative/agy-slot", nil); err == nil {
		t.Fatal("relative exe accepted")
	}
	if _, err := UnitFile("/bin/agy-slot", map[string]string{"AGY_SLOT_HOME": "/x\nExecStartPre=/bin/evil"}); err == nil {
		t.Fatal("newline in environment accepted")
	}
}

func TestServiceEnvOnlyKnownKeys(t *testing.T) {
	t.Setenv("AGY_SLOT_BACKEND", "file")
	t.Setenv("AGY_SLOT_DATA_DIR", "")
	t.Setenv("AGY_SLOT_UNRELATED", "x")
	t.Setenv("SECRET_TOKEN", "x")
	env := ServiceEnv()
	if env["AGY_SLOT_BACKEND"] != "file" {
		t.Fatalf("%v", env)
	}
	for k := range env {
		if k == "AGY_SLOT_UNRELATED" || k == "SECRET_TOKEN" || k == "AGY_SLOT_DATA_DIR" {
			t.Fatalf("unexpected key %s", k)
		}
	}
}
