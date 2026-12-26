package platform

import (
	"os/exec"
	"runtime"
	"strings"
)

type Notifier interface {
	Notify(title, body string) error
}

type OSNotifier struct{}

func (OSNotifier) Notify(title, body string) error {
	switch runtime.GOOS {
	case "darwin":
		script := `display notification "` + escapeApple(body) + `" with title "` + escapeApple(title) + `"`
		cmd := exec.Command("/usr/bin/osascript", "-e", script)
		if err := cmd.Start(); err != nil {
			return err
		}
		go cmd.Wait()
		return nil
	case "linux":
		if _, err := exec.LookPath("notify-send"); err != nil {
			return nil
		}
		cmd := exec.Command("notify-send", "-a", "agy-slot", "--", title, body)
		if err := cmd.Start(); err != nil {
			return err
		}
		go cmd.Wait()
		return nil
	default:
		return nil
	}
}

func escapeApple(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	// Keep the literal on one line and free of control characters.
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	return s
}
