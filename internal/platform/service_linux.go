//go:build linux

package platform

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const watchUnit = "agy-slot-watch.service"

type LinuxService struct{}

func NewServiceManager() ServiceManager { return &LinuxService{} }
func (s *LinuxService) Kind() string    { return "systemd-user" }

func unitDir() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".config", "systemd", "user")
}

func runSystemctl(args ...string) (string, error) {
	cmd := exec.Command("systemctl", append([]string{"--user"}, args...)...)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	msg := strings.TrimSpace(out.String() + "\n" + errb.String())
	return msg, err
}

func (s *LinuxService) Status() (ServiceStatus, error) {
	msg, err := runSystemctl("is-active", watchUnit)
	if err != nil && msg == "" {
		return ServiceStatus{Name: watchUnit, Detail: err.Error()}, nil
	}
	return ServiceStatus{Name: watchUnit, Active: msg == "active", Detail: msg}, nil
}

func (s *LinuxService) On(exe string) error {
	dir := unitDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	unit := fmt.Sprintf(`[Unit]
Description=agy-slot Antigravity quota watcher

[Service]
ExecStart=%s watch
Restart=on-failure
RestartSec=60

[Install]
WantedBy=default.target
`, exe)
	if err := os.WriteFile(filepath.Join(dir, watchUnit), []byte(unit), 0o644); err != nil {
		return err
	}
	if msg, err := runSystemctl("daemon-reload"); err != nil {
		return fmt.Errorf("systemctl daemon-reload: %w: %s", err, msg)
	}
	if msg, err := runSystemctl("enable", "--now", watchUnit); err != nil {
		return fmt.Errorf("systemctl enable --now: %w: %s", err, msg)
	}
	return nil
}

func (s *LinuxService) Off() error {
	if msg, err := runSystemctl("disable", "--now", watchUnit); err != nil {
		return fmt.Errorf("systemctl disable --now: %w: %s", err, msg)
	}
	return nil
}

func (s *LinuxService) Restart() error {
	if msg, err := runSystemctl("restart", watchUnit); err != nil {
		return fmt.Errorf("systemctl restart: %w: %s", err, msg)
	}
	return nil
}
