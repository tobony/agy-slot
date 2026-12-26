//go:build !windows

package platform

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestAntigravityProcesses(t *testing.T) {
	procs := []Proc{
		{PID: 1, Exe: "/Applications/Antigravity.app/Contents/MacOS/Antigravity", Args: []string{"/Applications/Antigravity.app/Contents/MacOS/Antigravity"}},
		{PID: 2, Exe: "/usr/local/bin/agy", Args: []string{"/usr/local/bin/agy", "usage"}},
		{PID: 3, Exe: "/usr/local/bin/agy", Args: []string{"/usr/local/bin/agy"}},
		{PID: 4, Exe: "/usr/bin/python3", Args: []string{"/usr/bin/python3", "x"}},
	}
	apps, agys := AntigravityProcesses(procs, "/usr/local/bin/agy", "/Applications/Antigravity.app")
	if len(apps) != 1 || apps[0].PID != 1 {
		t.Fatalf("apps=%+v", apps)
	}
	if len(agys) != 1 || agys[0].PID != 3 {
		t.Fatalf("agys=%+v", agys)
	}
}

func TestParsePSHandlesSpacesAndJunk(t *testing.T) {
	out := strings.Join([]string{
		"    1     0 /sbin/init splash",
		"  812     1 /Applications/Antigravity.app/Contents/Frameworks/Antigravity Helper (Renderer).app/Contents/MacOS/Antigravity Helper (Renderer) --type=renderer",
		" 9001   812 /opt/Antigravity-other/thing",
		" 9002     1 /home/u/.local/bin/agy -c",
		" 9003     1 agy usage",
		"garbage line",
		"12 notanumber /bin/x",
		" 77 1",
		"",
	}, "\n")
	procs := ParsePS(out)
	if len(procs) != 5 {
		t.Fatalf("parsed %d: %+v", len(procs), procs)
	}
	apps, agys := AntigravityProcesses(procs, "/home/u/.local/bin/agy", "/Applications/Antigravity.app/")
	if len(apps) != 1 || apps[0].PID != 812 {
		t.Fatalf("apps=%+v", apps)
	}
	if len(agys) != 1 || agys[0].PID != 9002 {
		t.Fatalf("agys=%+v", agys)
	}
	// A sibling directory sharing the prefix is not the app.
	apps, _ = AntigravityProcesses(procs, "", "/opt/Antigravity")
	if len(apps) != 0 {
		t.Fatalf("prefix matched a sibling path: %+v", apps)
	}
	// An empty app path matches nothing.
	apps, _ = AntigravityProcesses(procs, "", "")
	if len(apps) != 0 {
		t.Fatalf("empty app path matched: %+v", apps)
	}
}

func TestAntigravityProcessesSkipsSelf(t *testing.T) {
	procs := []Proc{{PID: os.Getpid(), Exe: "/x/agy", Args: []string{"/x/agy"}}}
	if _, agys := AntigravityProcesses(procs, "/x/agy", "/none"); len(agys) != 0 {
		t.Fatal("own process reported as a running agy")
	}
}

type stubRunner struct {
	res Result
	err error
}

func (s stubRunner) Run(context.Context, Cmd) (Result, error) { return s.res, s.err }

func TestPSInspectorFailsClosed(t *testing.T) {
	if _, err := (PSInspector{Runner: stubRunner{err: errors.New("no ps")}}).List(context.Background()); err == nil {
		t.Fatal("runner error swallowed")
	}
	if _, err := (PSInspector{Runner: stubRunner{res: Result{ExitCode: 1}}}).List(context.Background()); err == nil {
		t.Fatal("non-zero ps exit accepted")
	}
	if _, err := (PSInspector{Runner: stubRunner{res: Result{Stdout: "unparseable\n"}}}).List(context.Background()); err == nil {
		t.Fatal("empty process list accepted")
	}
	procs, err := (PSInspector{}).List(context.Background())
	if err != nil || len(procs) == 0 {
		t.Fatalf("real ps: %d %v", len(procs), err)
	}
}

func TestExecRunner(t *testing.T) {
	r := ExecRunner{}
	if _, err := r.Run(context.Background(), Cmd{}); err == nil {
		t.Fatal("empty path accepted")
	}
	res, err := r.Run(context.Background(), Cmd{Path: "/bin/sh", Args: []string{"-c", "echo out; echo err >&2; exit 3"}})
	if err != nil || res.ExitCode != 3 || res.Stdout != "out\n" || res.Stderr != "err\n" {
		t.Fatalf("%+v %v", res, err)
	}
	// Env is replaced, not inherited.
	t.Setenv("AGY_SLOT_TEST_LEAK", "leak")
	res, err = r.Run(context.Background(), Cmd{Path: "/bin/sh", Args: []string{"-c", "echo \"[$AGY_SLOT_TEST_LEAK][$ONLY]\""}, Env: []string{"ONLY=1"}})
	if err != nil || res.Stdout != "[][1]\n" {
		t.Fatalf("%+v %v", res, err)
	}
	// Arguments are never interpreted by a shell.
	res, err = r.Run(context.Background(), Cmd{Path: "/bin/echo", Args: []string{"$(id)", ";", "`id`"}})
	if err != nil || res.Stdout != "$(id) ; `id`\n" {
		t.Fatalf("%+v %v", res, err)
	}
	start := time.Now()
	res, err = r.Run(context.Background(), Cmd{Path: "/bin/sh", Args: []string{"-c", "echo partial; sleep 30"}, Timeout: 200 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("timeout not reported: %+v %v", res, err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("timeout not enforced")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Run(ctx, Cmd{Path: "/bin/sh", Args: []string{"-c", "sleep 30"}}); err == nil {
		t.Fatal("cancelled context not reported")
	}
}

func TestEscapeApple(t *testing.T) {
	got := escapeApple("a\"b\\c\nd\x00e")
	if got != `a\"b\\c de` {
		t.Fatalf("%q", got)
	}
}
