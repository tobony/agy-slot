//go:build !windows

package platform

import (
	"os"
	"os/exec"
	"syscall"
)

// SpawnDetached starts path in its own session and does not wait for it.
// With logPath set, the child's output is appended there (0600).
func SpawnDetached(path string, args []string, logPath string) error {
	cmd := exec.Command(path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if logPath != "" {
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		cmd.Stdout = f
		cmd.Stderr = f
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	// Reap in the background so a long-lived parent (watch) does not collect
	// zombies; a short-lived parent simply exits first.
	go func() { _ = cmd.Wait() }()
	return nil
}
