package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/tobony/agy-slot/internal/platform"
)

type RuntimeAction struct {
	Component string `json:"component"`
	Action    string `json:"action"`
	Detail    string `json:"detail,omitempty"`
}

type RuntimeReport struct {
	Actions  []RuntimeAction `json:"actions"`
	Warnings []string        `json:"warnings,omitempty"`
}

type paseoAgent struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Status   string `json:"status"`
	Provider string `json:"provider"`
}

var activeCountRE = regexp.MustCompile(`\d+`)

// serverStatusClass classifies the shared agy server. inactive is true when
// no server is running. safe is true only when the output explicitly reports
// zero active turns/conversations; unknown output never authorizes a restart.
func serverStatusClass(out string) (inactive, safe, known bool) {
	low := strings.ToLower(out)
	if strings.Contains(low, "status: inactive") || strings.Contains(low, "status: stopped") ||
		strings.Contains(low, "not running") || strings.Contains(low, "is not running") ||
		strings.TrimSpace(low) == "inactive" {
		return true, true, true
	}
	for _, line := range strings.Split(low, "\n") {
		if !strings.Contains(line, "active turn") && !strings.Contains(line, "active conversation") &&
			!strings.Contains(line, "active session") {
			continue
		}
		nums := activeCountRE.FindAllString(line, -1)
		if len(nums) == 0 {
			continue
		}
		known = true
		safe = true
		for _, ns := range nums {
			var n int
			if _, err := fmt.Sscan(ns, &n); err == nil && n > 0 {
				safe = false
			}
		}
		return false, safe, true
	}
	return false, false, known
}

func (a *App) reloadAgyServer(ctx context.Context, dryRun bool) (RuntimeReport, error) {
	var rep RuntimeReport
	if a.Paths.AgyPath == "" {
		return rep, nil
	}
	if st, err := os.Stat(a.Paths.AgyPath); err != nil || st.IsDir() {
		return rep, nil
	}
	res, err := a.Runner.Run(ctx, platform.Cmd{
		Path:    a.Paths.AgyPath,
		Args:    []string{"server", "status"},
		Timeout: 20 * time.Second,
	})
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return rep, nil
		}
		return rep, fmt.Errorf("agy server status: %w", err)
	}
	out := res.Stdout + "\n" + res.Stderr
	if res.ExitCode != 0 {
		return rep, fmt.Errorf("agy server status exited with code %d", res.ExitCode)
	}
	inactive, safe, known := serverStatusClass(out)
	if inactive {
		return rep, nil
	}
	if !known {
		return rep, errors.New("cannot determine whether agy server has active turns; not restarting it")
	}
	if !safe {
		rep.Actions = append(rep.Actions, RuntimeAction{Component: "agy-server", Action: "skipped", Detail: "active turns are running"})
		return rep, nil
	}
	if dryRun {
		rep.Actions = append(rep.Actions, RuntimeAction{Component: "agy-server", Action: "would-restart", Detail: "no active turns"})
		return rep, nil
	}
	res, err = a.Runner.Run(ctx, platform.Cmd{
		Path:    a.Paths.AgyPath,
		Args:    []string{"server", "restart", "--force"},
		Timeout: 60 * time.Second,
	})
	if err != nil {
		return rep, fmt.Errorf("agy server restart: %w", err)
	}
	if res.ExitCode != 0 {
		return rep, fmt.Errorf("agy server restart exited with code %d", res.ExitCode)
	}
	rep.Actions = append(rep.Actions, RuntimeAction{Component: "agy-server", Action: "restarted", Detail: "conversations preserved"})
	return rep, nil
}

func decodePaseoAgents(out string) ([]paseoAgent, error) {
	var list []paseoAgent
	if err := json.Unmarshal([]byte(out), &list); err == nil {
		return list, nil
	}
	var wrapper struct {
		Agents []paseoAgent `json:"agents"`
	}
	if err := json.Unmarshal([]byte(out), &wrapper); err != nil {
		return nil, err
	}
	return wrapper.Agents, nil
}

func (a *App) reloadPaseoAgents(ctx context.Context, dryRun bool) (RuntimeReport, error) {
	var rep RuntimeReport
	if a.Paths.PaseoPath == "" {
		return rep, nil
	}
	if st, err := os.Stat(a.Paths.PaseoPath); err != nil || st.IsDir() {
		return rep, nil
	}
	res, err := a.Runner.Run(ctx, platform.Cmd{
		Path:    a.Paths.PaseoPath,
		Args:    []string{"ls", "--json"},
		Timeout: 30 * time.Second,
	})
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return rep, nil
		}
		return rep, fmt.Errorf("paseo ls: %w", err)
	}
	if res.ExitCode != 0 {
		return rep, fmt.Errorf("paseo ls exited with code %d", res.ExitCode)
	}
	agents, err := decodePaseoAgents(res.Stdout)
	if err != nil {
		return rep, errors.New("paseo ls output is not understood")
	}
	for _, ag := range agents {
		if !strings.HasPrefix(strings.ToLower(ag.Provider), "antigravity") {
			continue
		}
		name := ag.Name
		if name == "" {
			name = ag.ID
		}
		switch strings.ToLower(ag.Status) {
		case "idle":
			if dryRun {
				rep.Actions = append(rep.Actions, RuntimeAction{Component: "paseo", Action: "would-reload", Detail: name})
				continue
			}
			r, rerr := a.Runner.Run(ctx, platform.Cmd{
				Path:    a.Paths.PaseoPath,
				Args:    []string{"agent", "reload", ag.ID},
				Timeout: 120 * time.Second,
			})
			if rerr != nil {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("paseo agent %s reload failed: %v", name, rerr))
				continue
			}
			if r.ExitCode != 0 {
				rep.Warnings = append(rep.Warnings, fmt.Sprintf("paseo agent %s reload exited with code %d", name, r.ExitCode))
				continue
			}
			rep.Actions = append(rep.Actions, RuntimeAction{Component: "paseo", Action: "reloaded", Detail: name})
		case "running":
			rep.Actions = append(rep.Actions, RuntimeAction{Component: "paseo", Action: "skipped", Detail: name + " is running; reload after it becomes idle"})
		default:
			rep.Actions = append(rep.Actions, RuntimeAction{Component: "paseo", Action: "skipped", Detail: name + " status " + ag.Status})
		}
	}
	return rep, nil
}

// ReloadRuntime asks the shared agy server and Paseo antigravity agents to
// pick up the new credential. It is fail-safe: active turns and running
// agents are never interrupted, and unknown server status is skipped.
func (a *App) ReloadRuntime(ctx context.Context, dryRun bool) RuntimeReport {
	var rep RuntimeReport
	srv, err := a.reloadAgyServer(ctx, dryRun)
	if err != nil {
		rep.Warnings = append(rep.Warnings, err.Error())
	} else {
		rep.Actions = append(rep.Actions, srv.Actions...)
		rep.Warnings = append(rep.Warnings, srv.Warnings...)
	}
	paseo, err := a.reloadPaseoAgents(ctx, dryRun)
	if err != nil {
		rep.Warnings = append(rep.Warnings, err.Error())
	} else {
		rep.Actions = append(rep.Actions, paseo.Actions...)
		rep.Warnings = append(rep.Warnings, paseo.Warnings...)
	}
	return rep
}

func (a *App) printRuntimeReport(rep RuntimeReport) {
	for _, act := range rep.Actions {
		a.out("runtime: %s %s (%s)", act.Component, act.Action, act.Detail)
	}
	for _, w := range rep.Warnings {
		a.errf("warning: runtime reload: %s", w)
	}
}
