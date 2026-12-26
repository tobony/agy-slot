//go:build !windows

package platform

import "testing"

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
