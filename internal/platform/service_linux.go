//go:build linux

package platform

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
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

// systemdQuote renders s as one double-quoted systemd word. Specifier (%)
// and variable ($) expansion are neutralised, and control characters, which
// could start a new directive, are rejected.
func systemdQuote(s string) (string, error) {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r < 0x20 || r == 0x7f:
			return "", fmt.Errorf("refusing to write a control character into the unit file")
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '%':
			b.WriteString("%%")
		case r == '$':
			b.WriteString("$$")
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String(), nil
}

// UnitFile renders the watch unit. env carries the AGY_SLOT_* settings in
// effect when the service was enabled, so the service resolves the same
// backend, data directory, and agy binary as the interactive CLI. None of
// them is a secret.
func UnitFile(exe string, env map[string]string) (string, error) {
	if !filepath.IsAbs(exe) {
		return "", fmt.Errorf("executable path %q is not absolute", exe)
	}
	qexe, err := systemdQuote(exe)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("[Unit]\nDescription=agy-slot Antigravity quota watcher\n\n[Service]\n")
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		q, err := systemdQuote(k + "=" + env[k])
		if err != nil {
			return "", err
		}
		b.WriteString("Environment=" + q + "\n")
	}
	b.WriteString("ExecStart=" + qexe + " watch\n")
	b.WriteString("Restart=on-failure\nRestartSec=60\n\n[Install]\nWantedBy=default.target\n")
	return b.String(), nil
}

func (s *LinuxService) On(exe string) error {
	dir := unitDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	unit, err := UnitFile(exe, ServiceEnv())
	if err != nil {
		return err
	}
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
