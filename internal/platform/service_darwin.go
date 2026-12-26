//go:build darwin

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

const watchLabel = "com.agy-slot.watch"

type DarwinService struct{}

func NewServiceManager() ServiceManager { return &DarwinService{} }
func (s *DarwinService) Kind() string   { return "launchd" }

func plistPath() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Library", "LaunchAgents", watchLabel+".plist")
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}

// plistEnv renders the AGY_SLOT_* settings so the agent uses the same
// backend and paths as the interactive CLI.
func plistEnv(env map[string]string) string {
	if len(env) == 0 {
		return ""
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("  <key>EnvironmentVariables</key>\n  <dict>\n")
	for _, k := range keys {
		b.WriteString("    <key>" + xmlEscape(k) + "</key><string>" + xmlEscape(env[k]) + "</string>\n")
	}
	b.WriteString("  </dict>\n")
	return b.String()
}

func runLaunchctl(args ...string) (string, error) {
	cmd := exec.Command("/bin/launchctl", args...)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	return strings.TrimSpace(out.String() + "\n" + errb.String()), err
}

func (s *DarwinService) Status() (ServiceStatus, error) {
	msg, err := runLaunchctl("print", fmt.Sprintf("gui/%d/%s", os.Getuid(), watchLabel))
	if err != nil {
		return ServiceStatus{Name: watchLabel, Active: false, Detail: strings.TrimSpace(msg)}, nil
	}
	return ServiceStatus{Name: watchLabel, Active: true, Detail: "loaded"}, nil
}

func (s *DarwinService) On(exe string) error {
	h, _ := os.UserHomeDir()
	logDir := filepath.Join(h, "Library", "Logs", "agy-slot")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(plistPath()), 0o755); err != nil {
		return err
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>watch</string>
  </array>
%s  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>60</integer>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, watchLabel, xmlEscape(exe), plistEnv(ServiceEnv()), xmlEscape(filepath.Join(logDir, "watch.log")), xmlEscape(filepath.Join(logDir, "watch.err.log")))
	if err := os.WriteFile(plistPath(), []byte(plist), 0o600); err != nil {
		return err
	}
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	_, _ = runLaunchctl("bootout", domain+"/"+watchLabel)
	if msg, err := runLaunchctl("bootstrap", domain, plistPath()); err != nil {
		return fmt.Errorf("launchctl bootstrap: %w: %s", err, msg)
	}
	return nil
}

func (s *DarwinService) Off() error {
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	msg, err := runLaunchctl("bootout", domain+"/"+watchLabel)
	if err != nil && !strings.Contains(strings.ToLower(msg), "not find") {
		return fmt.Errorf("launchctl bootout: %w: %s", err, msg)
	}
	return nil
}

func (s *DarwinService) Restart() error {
	_ = s.Off()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return s.On(exe)
}
