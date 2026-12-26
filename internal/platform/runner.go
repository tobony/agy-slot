package platform

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type Cmd struct {
	Path    string
	Args    []string
	Stdin   string
	Env     []string
	Dir     string
	Timeout time.Duration
}

type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

type Runner interface {
	Run(ctx context.Context, c Cmd) (Result, error)
}

type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, c Cmd) (Result, error) {
	if c.Path == "" {
		return Result{}, errors.New("empty executable path")
	}
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, c.Path, c.Args...)
	// If the child leaves a grandchild holding the output pipes, do not wait
	// on it forever after the kill.
	cmd.WaitDelay = 5 * time.Second
	if c.Stdin != "" {
		cmd.Stdin = strings.NewReader(c.Stdin)
	}
	if c.Env != nil {
		cmd.Env = c.Env
	}
	if c.Dir != "" {
		cmd.Dir = c.Dir
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	res := Result{}
	err := cmd.Run()
	if ctx.Err() != nil {
		// Killed by timeout or cancellation: partial output is not a result.
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return res, fmt.Errorf("%s timed out after %s", filepath.Base(c.Path), c.Timeout)
		}
		return res, ctx.Err()
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			res.ExitCode = ee.ExitCode()
			res.Stdout = out.String()
			res.Stderr = errb.String()
			return res, nil
		}
		return res, err
	}
	res.Stdout = out.String()
	res.Stderr = errb.String()
	return res, nil
}
