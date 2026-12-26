package platform

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Proc struct {
	PID  int
	PPID int
	Exe  string
	Comm string
	Args []string
	// Cmdline is the unsplit argument string as ps printed it.
	Cmdline string
}

type Inspector interface {
	List(ctx context.Context) ([]Proc, error)
}

// ParsePS parses `ps -o pid=,ppid=,args=` output. Only the two numeric
// columns are split on whitespace; the rest of the line is kept verbatim in
// Cmdline because executable paths may contain spaces (macOS app bundles).
func ParsePS(out string) []Proc {
	var procs []Proc
	for _, line := range strings.Split(out, "\n") {
		rest := strings.TrimLeft(line, " \t")
		pidStr, rest, ok := cutField(rest)
		if !ok {
			continue
		}
		ppidStr, rest, ok := cutField(rest)
		if !ok {
			continue
		}
		pid, err1 := strconv.Atoi(pidStr)
		ppid, err2 := strconv.Atoi(ppidStr)
		if err1 != nil || err2 != nil || rest == "" {
			continue
		}
		args := strings.Fields(rest)
		procs = append(procs, Proc{PID: pid, PPID: ppid, Comm: args[0], Exe: args[0], Args: args, Cmdline: rest})
	}
	return procs
}

func cutField(s string) (field, rest string, ok bool) {
	i := strings.IndexAny(s, " \t")
	if i <= 0 {
		return "", "", false
	}
	return s[:i], strings.TrimLeft(s[i:], " \t"), true
}

// hasPathPrefix reports whether cmdline starts with the path prefix followed
// by a path or argument boundary, so /opt/Antigravity does not match
// /opt/Antigravity-other.
func hasPathPrefix(cmdline, prefix string) bool {
	if prefix == "" || !strings.HasPrefix(cmdline, prefix) {
		return false
	}
	if len(cmdline) == len(prefix) {
		return true
	}
	switch cmdline[len(prefix)] {
	case '/', '\\', ' ', '\t':
		return true
	}
	return false
}

// AntigravityProcesses splits procs into desktop-app processes and terminal
// agy sessions. Short-lived `agy usage` probes are ignored.
func AntigravityProcesses(procs []Proc, agyPath, appPath string) (apps []Proc, agys []Proc) {
	appPrefix := strings.TrimRight(appPath, "/")
	self := os.Getpid()
	for _, p := range procs {
		if p.PID == self {
			continue
		}
		cmdline := p.Cmdline
		if cmdline == "" {
			cmdline = strings.Join(p.Args, " ")
		}
		exe := p.Exe
		if exe == "" && len(p.Args) > 0 {
			exe = p.Args[0]
		}
		if hasPathPrefix(cmdline, appPrefix) || hasPathPrefix(p.Comm, appPrefix) {
			apps = append(apps, p)
			continue
		}
		if (agyPath != "" && exe == agyPath) || filepath.Base(exe) == "agy" {
			if len(p.Args) > 1 && p.Args[1] == "usage" {
				continue
			}
			agys = append(agys, p)
		}
	}
	return apps, agys
}
