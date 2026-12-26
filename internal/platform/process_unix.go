//go:build !windows

package platform

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

type PSInspector struct {
	Runner Runner
}

func (p PSInspector) List(ctx context.Context) ([]Proc, error) {
	r := p.Runner
	if r == nil {
		r = ExecRunner{}
	}
	res, err := r.Run(ctx, Cmd{
		Path:    psPath(),
		Args:    []string{"-axww", "-o", "pid=,ppid=,args="},
		Timeout: 15 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("ps exited with status %d", res.ExitCode)
	}
	out := ParsePS(res.Stdout)
	if len(out) == 0 {
		// At the very least ps itself is running; an empty list means the
		// output was not understood, which must not read as "nothing runs".
		return nil, errors.New("ps returned no parsable processes")
	}
	return out, nil
}

func psPath() string {
	for _, p := range []string{"/bin/ps", "/usr/bin/ps"} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return "ps"
}
