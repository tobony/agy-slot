package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/tobony/agy-slot/internal/store"
)

type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

func (a *App) Doctor() []Check {
	var checks []Check
	add := func(name, status, detail string) {
		checks = append(checks, Check{Name: name, Status: status, Detail: detail})
	}
	add("version", "ok", "agy-slot")
	add("live backend", "ok", a.Live.Name())
	add("vault backend", "ok", a.Vault.StoreName())
	add("data dir", "ok", a.Paths.DataDir)

	if st, err := os.Stat(a.Paths.DataDir); err != nil {
		add("data dir perms", "fail", err.Error())
	} else if st.Mode().Perm()&0o077 != 0 {
		add("data dir perms", "warn", fmt.Sprintf("%o (expected 0700)", st.Mode().Perm()))
	} else {
		add("data dir perms", "ok", fmt.Sprintf("%o", st.Mode().Perm()))
	}

	if st, err := os.Stat(a.Paths.AgyPath); err != nil {
		add("agy binary", "fail", a.Paths.AgyPath+": "+err.Error())
	} else if st.Mode()&0o111 == 0 {
		add("agy binary", "fail", a.Paths.AgyPath+" is not executable")
	} else {
		add("agy binary", "ok", a.Paths.AgyPath)
	}

	if email, _, err := a.currentEmail(); err != nil {
		add("active login", "warn", err.Error())
	} else {
		add("active login", "ok", email)
	}

	m, err := store.LoadMeta(a.Paths)
	if err != nil {
		add("accounts.json", "fail", err.Error())
	} else {
		add("accounts.json", "ok", fmt.Sprintf("%d accounts", len(m.Accounts)))
		bad := 0
		for _, n := range m.Order {
			acc := m.Accounts[n]
			if acc == nil {
				continue
			}
			if _, err := a.loadSnapshot(acc.Email); err != nil {
				bad++
				add("snapshot "+n, "fail", err.Error())
			}
		}
		if bad == 0 && len(m.Order) > 0 {
			add("vault snapshots", "ok", fmt.Sprintf("%d readable", len(m.Order)))
		}
	}

	s, err := store.LoadSettings(a.Paths)
	if err != nil {
		add("config.json", "fail", err.Error())
	} else {
		add("auto-switch", map[bool]string{true: "warn", false: "ok"}[s.AutoSwitch],
			fmt.Sprintf("auto=%v interval=%d threshold=%d scope=%s", s.AutoSwitch, s.IntervalMin, s.ThresholdPct, s.Scope))
		add("guard", map[bool]string{true: "ok", false: "warn"}[s.Guard], fmt.Sprintf("guard=%v", s.Guard))
	}

	svc := a.serviceStatus()
	status := "warn"
	if svc.Active {
		status = "ok"
	}
	add("watch service", status, svc.Name+" "+svc.Detail)

	if _, err := os.Stat(a.Paths.GuardMarker); err == nil {
		add("keyring marker", "warn", a.Paths.GuardMarker+" exists (run: agy-slot guard on, or remove it)")
	} else {
		add("keyring marker", "ok", "absent")
	}

	if runtimeIsHeadless() {
		add("headless environment", "warn", "no desktop keyring assumed; file backend is lower assurance than OS keyring")
	}
	add("scope file", "info", filepath.Clean(a.Paths.ScopeFile))
	return checks
}

func runtimeIsHeadless() bool {
	if runtime.GOOS == "darwin" {
		return false
	}
	return os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == ""
}
