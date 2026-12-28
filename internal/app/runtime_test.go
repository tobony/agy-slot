package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tobony/agy-slot/internal/platform"
)

type scriptRunner struct {
	fn func(platform.Cmd) (platform.Result, error)
}

func (s scriptRunner) Run(_ context.Context, c platform.Cmd) (platform.Result, error) {
	return s.fn(c)
}

func TestReloadAgyServerOnlyWhenIdle(t *testing.T) {
	a, _, p := newTestApp(t)
	if err := os.WriteFile(p.AgyPath, []byte("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	var calls []string
	a.Runner = scriptRunner{fn: func(c platform.Cmd) (platform.Result, error) {
		calls = append(calls, strings.Join(c.Args, " "))
		if len(c.Args) >= 2 && c.Args[0] == "server" && c.Args[1] == "status" {
			return platform.Result{Stdout: "Status: running\nActive turns: 0\n"}, nil
		}
		if len(c.Args) >= 2 && c.Args[0] == "server" && c.Args[1] == "restart" {
			return platform.Result{}, nil
		}
		return platform.Result{}, errors.New("unexpected")
	}}
	rep := a.ReloadRuntime(context.Background(), false)
	if len(rep.Warnings) != 0 {
		t.Fatalf("warnings=%v", rep.Warnings)
	}
	if len(calls) != 2 || calls[1] != "server restart --force" {
		t.Fatalf("calls=%v", calls)
	}
	if len(rep.Actions) != 1 || rep.Actions[0].Action != "restarted" {
		t.Fatalf("actions=%+v", rep.Actions)
	}

	calls = nil
	a.Runner = scriptRunner{fn: func(c platform.Cmd) (platform.Result, error) {
		calls = append(calls, strings.Join(c.Args, " "))
		return platform.Result{Stdout: "Status: running\nActive turns: 3\n"}, nil
	}}
	rep = a.ReloadRuntime(context.Background(), false)
	if len(calls) != 1 || len(rep.Actions) != 1 || rep.Actions[0].Action != "skipped" {
		t.Fatalf("calls=%v actions=%+v", calls, rep.Actions)
	}

	calls = nil
	a.Runner = scriptRunner{fn: func(c platform.Cmd) (platform.Result, error) {
		calls = append(calls, strings.Join(c.Args, " "))
		return platform.Result{Stdout: "Status: running\n"}, nil
	}}
	rep = a.ReloadRuntime(context.Background(), false)
	if len(calls) != 1 || len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "cannot determine") {
		t.Fatalf("calls=%v rep=%+v", calls, rep)
	}

	calls = nil
	a.Runner = scriptRunner{fn: func(c platform.Cmd) (platform.Result, error) {
		calls = append(calls, strings.Join(c.Args, " "))
		return platform.Result{Stdout: "Status: inactive\n"}, nil
	}}
	rep = a.ReloadRuntime(context.Background(), false)
	if len(calls) != 1 || len(rep.Actions) != 0 || len(rep.Warnings) != 0 {
		t.Fatalf("calls=%v rep=%+v", calls, rep)
	}
}

func TestReloadPaseoIdleAgentsOnly(t *testing.T) {
	a, _, p := newTestApp(t)
	if err := os.WriteFile(p.AgyPath, []byte("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	paseo := filepath.Join(p.Home, "paseo")
	if err := os.WriteFile(paseo, []byte("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	a.Paths.PaseoPath = paseo
	var calls []string
	a.Runner = scriptRunner{fn: func(c platform.Cmd) (platform.Result, error) {
		if len(c.Args) > 0 && c.Args[0] == "server" {
			return platform.Result{Stdout: "Status: inactive\n"}, nil
		}
		calls = append(calls, strings.Join(c.Args, " "))
		if len(c.Args) == 2 && c.Args[0] == "ls" && c.Args[1] == "--json" {
			return platform.Result{Stdout: `[
				{"id":"a1","name":"work","status":"idle","provider":"antigravity"},
				{"id":"a2","name":"busy","status":"running","provider":"antigravity"},
				{"id":"x1","name":"other","status":"idle","provider":"codex"}
			]`}, nil
		}
		if len(c.Args) == 3 && c.Args[0] == "agent" && c.Args[1] == "reload" {
			return platform.Result{}, nil
		}
		return platform.Result{}, errors.New("unexpected")
	}}
	rep := a.ReloadRuntime(context.Background(), false)
	if len(rep.Warnings) != 0 {
		t.Fatalf("warnings=%v", rep.Warnings)
	}
	if len(calls) != 2 || calls[1] != "agent reload a1" {
		t.Fatalf("calls=%v", calls)
	}
	if len(rep.Actions) != 2 {
		t.Fatalf("actions=%+v", rep.Actions)
	}
	if rep.Actions[0].Action != "reloaded" || rep.Actions[0].Detail != "work" {
		t.Fatalf("actions=%+v", rep.Actions)
	}
	if rep.Actions[1].Action != "skipped" || !strings.Contains(rep.Actions[1].Detail, "busy") {
		t.Fatalf("actions=%+v", rep.Actions)
	}
}

func TestUseReloadRuntime(t *testing.T) {
	a, live, p := newTestApp(t)
	if err := os.WriteFile(p.AgyPath, []byte("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	live.raw = tok("a@example.com")
	if err := a.SaveAccount("a"); err != nil {
		t.Fatal(err)
	}
	live.raw = tok("b@example.com")
	if err := a.SaveAccount("b"); err != nil {
		t.Fatal(err)
	}
	live.raw = tok("a@example.com")
	restarted := false
	a.Runner = scriptRunner{fn: func(c platform.Cmd) (platform.Result, error) {
		if len(c.Args) >= 2 && c.Args[0] == "server" && c.Args[1] == "status" {
			return platform.Result{Stdout: "Status: running\nActive turns: 0\n"}, nil
		}
		if len(c.Args) >= 2 && c.Args[0] == "server" && c.Args[1] == "restart" {
			restarted = true
			return platform.Result{}, nil
		}
		return platform.Result{}, errors.New("unexpected")
	}}
	if err := a.Use("b", UseOptions{ReloadRuntime: true}); err != nil {
		t.Fatal(err)
	}
	if !restarted || liveEmail(live) != "b@example.com" {
		t.Fatalf("restarted=%v live=%q", restarted, liveEmail(live))
	}
}
