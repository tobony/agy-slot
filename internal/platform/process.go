//go:build !windows

package platform

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Proc struct {
	PID  int
	PPID int
	Exe  string
	Comm string
	Args []string
}

type Inspector interface {
	List(ctx context.Context) ([]Proc, error)
}

type PSInspector struct {
	Runner Runner
}

func (p PSInspector) List(ctx context.Context) ([]Proc, error) {
	r := p.Runner
	if r == nil {
		r = ExecRunner{}
	}
	res, err := r.Run(ctx, Cmd{
		Path:    "ps",
		Args:    []string{"-axww", "-o", "pid=,ppid=,comm=,args="},
		Timeout: 15 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	var out []Proc
	for _, line := range strings.Split(res.Stdout, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil {
			continue
		}
		comm := f[2]
		args := append([]string{}, f[3:]...)
		exe := args[0]
		if exe == "" {
			exe = comm
		}
		out = append(out, Proc{PID: pid, PPID: ppid, Comm: comm, Exe: exe, Args: args})
	}
	return out, nil
}

func AntigravityProcesses(procs []Proc, agyPath, appPath string) (apps []Proc, agys []Proc) {
	appPrefix := strings.TrimRight(appPath, "/")
	for _, p := range procs {
		exe := p.Exe
		if exe == "" && len(p.Args) > 0 {
			exe = p.Args[0]
		}
		base := filepath.Base(exe)
		if appPrefix != "" && (strings.HasPrefix(exe, appPrefix) || strings.HasPrefix(p.Comm, appPrefix)) {
			apps = append(apps, p)
			continue
		}
		if exe == agyPath || base == "agy" {
			if len(p.Args) > 1 && p.Args[1] == "usage" {
				continue
			}
			agys = append(agys, p)
		}
	}
	return apps, agys
}
