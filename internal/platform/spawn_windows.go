//go:build windows

package platform

import (
	"os"
	"os/exec"
)

func SpawnDetached(path string, args []string, logPath string) error {
	cmd := exec.Command(path, args...)
	if logPath != "" {
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		cmd.Stdout = f
		cmd.Stderr = f
		err = cmd.Start()
		f.Close()
		return err
	}
	return cmd.Start()
}
