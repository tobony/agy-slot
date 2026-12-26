//go:build windows

package platform

import "context"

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

type PSInspector struct{}

func (PSInspector) List(ctx context.Context) ([]Proc, error) { return nil, nil }

func AntigravityProcesses(procs []Proc, agyPath, appPath string) (apps []Proc, agys []Proc) {
	return nil, nil
}
