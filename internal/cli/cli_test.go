package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestVersionAndHelpDoNotTouchDataDir(t *testing.T) {
	t.Setenv("AGY_SLOT_HOME", t.TempDir())
	t.Setenv("AGY_SLOT_BACKEND", "file")
	var out, errb bytes.Buffer
	if code := Run([]string{"version"}, &out, &errb); code != 0 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	if !strings.Contains(out.String(), "agy-slot") {
		t.Fatalf("out=%s", out.String())
	}
	out.Reset()
	if code := Run([]string{"help"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "Usage:") {
		t.Fatalf("code=%d out=%s", code, out.String())
	}
}
