package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/tobony/agy-slot/internal/app"
	"github.com/tobony/agy-slot/internal/core"
	"github.com/tobony/agy-slot/internal/store"
)

func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printHelp(stdout)
		return 0
	}
	cmd := args[0]
	rest := args[1:]
	if cmd == "help" || cmd == "-h" || cmd == "--help" {
		printHelp(stdout)
		return 0
	}
	if cmd == "version" || cmd == "--version" {
		fmt.Fprintf(stdout, "agy-slot %s\n", core.Version)
		return 0
	}
	a, err := app.New(store.DefaultPaths(), "")
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	a.Out = stdout
	a.Err = stderr

	var runErr error
	switch cmd {
	case "status":
		runErr = cmdStatus(a, rest)
	case "doctor":
		runErr = cmdDoctor(a, rest)
	case "list":
		runErr = cmdList(a, rest)
	case "save":
		runErr = cmdSave(a, rest)
	case "use":
		runErr = cmdUse(a, rest, false)
	case "next":
		runErr = cmdNext(a, rest)
	case "hold":
		runErr = cmdHold(a, rest)
	case "resume":
		runErr = a.Resume()
	case "order":
		runErr = cmdOrder(a, rest)
	case "move":
		runErr = cmdMove(a, rest)
	case "rename":
		runErr = cmdRename(a, rest)
	case "remove":
		runErr = cmdRemove(a, rest)
	case "usage":
		runErr = cmdUsage(a, rest)
	case "watch":
		runErr = cmdWatch(a, rest)
	case "service":
		runErr = cmdService(a, rest)
	case "guard":
		runErr = cmdGuard(a, rest)
	case "interval":
		runErr = cmdSettingInt(a, rest, "interval")
	case "threshold":
		runErr = cmdSettingInt(a, rest, "threshold")
	case "holdtime":
		runErr = cmdSettingFloat(a, rest)
	case "audit":
		runErr = cmdAudit(a, rest)
	case "_follow":
		runErr = cmdFollow(a, rest)
	default:
		fmt.Fprintf(stderr, "unknown command: %s\n", cmd)
		printHelp(stderr)
		return 2
	}
	if runErr != nil {
		fmt.Fprintln(stderr, "error:", runErr)
		return 1
	}
	return 0
}

func printHelp(w io.Writer) {
	fmt.Fprint(w, `agy-slot: Antigravity account session manager

Usage:
  agy-slot status [-q] [--json]
  agy-slot doctor [--json]
  agy-slot list [--json]
  agy-slot save NAME
  agy-slot use NAME [--dry-run] [--restart-app] [--hold HOURS]
  agy-slot next [--dry-run] [--restart-app] [--hold HOURS]
  agy-slot hold [HOURS] [--account NAME]
  agy-slot resume
  agy-slot order [--show | NAME...]
  agy-slot move NAME POSITION
  agy-slot rename OLD NEW
  agy-slot remove NAME --yes
  agy-slot usage [--all] [--json]
  agy-slot watch [--once] [--interval MIN] [--threshold PCT] [--auto]
  agy-slot service [status|on|off|restart]
  agy-slot guard [status|on|off]
  agy-slot interval [MIN]
  agy-slot threshold [PCT]
  agy-slot holdtime [HOURS]
  agy-slot audit [-n N]

Environment:
  AGY_SLOT_BACKEND=auto|keyring|file
  AGY_SLOT_DATA_DIR=/path
  AGY_SLOT_AGY=/path/to/agy
  AGY_SLOT_APP=/path/to/Antigravity
  AGY_SLOT_HOME=/path
`)
}

func newFlag(name string, w io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(w)
	return fs
}

// parseFlex accepts flags before or after positional arguments.
func parseFlex(fs *flag.FlagSet, args []string, valueFlags map[string]bool) error {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && valueFlags[a] {
				if i+1 < len(args) {
					i++
					flags = append(flags, args[i])
				}
			}
			continue
		}
		pos = append(pos, a)
	}
	return fs.Parse(append(flags, pos...))
}

func printJSON(w io.Writer, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(b))
	return err
}

func cmdStatus(a *app.App, args []string) error {
	fs := newFlag("status", a.Err)
	quick := fs.Bool("q", false, "skip live quota query")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := parseFlex(fs, args, nil); err != nil {
		return err
	}
	rep, err := a.Status(*quick)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(a.Out, rep)
	}
	fmt.Fprintf(a.Out, "current: %s (%s)\n", orDash(rep.Current), orDash(rep.Email))
	fmt.Fprintf(a.Out, "backend: live=%s vault=%s\n", rep.Backend, rep.Vault)
	fmt.Fprintf(a.Out, "service: %s active=%v\n", rep.Service, rep.ServiceOn)
	fmt.Fprintf(a.Out, "auto-switch: %v interval=%d threshold=%d scope=%s\n", rep.Settings.AutoSwitch, rep.Settings.IntervalMin, rep.Settings.ThresholdPct, rep.Settings.Scope)
	if rep.Hold != nil {
		fmt.Fprintf(a.Out, "hold: %s until %s\n", rep.Hold.Account, rep.Hold.Until)
	}
	for i, acc := range rep.Accounts {
		mark := " "
		if acc.Alias == rep.Current {
			mark = "*"
		}
		fmt.Fprintf(a.Out, "%s %d. %-16s %s\n", mark, i+1, acc.Alias, acc.Email)
	}
	if rep.UsageErr != "" {
		fmt.Fprintf(a.Out, "usage: %s\n", rep.UsageErr)
	} else {
		printUsageRows(a.Out, rep.Usage)
	}
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func printUsageRows(w io.Writer, rows []core.UsageRow) {
	for _, r := range rows {
		reset := "-"
		if r.Reset != nil {
			reset = r.Reset.Local().Format("01-02 15:04")
		}
		fmt.Fprintf(w, "  %-24s %-28s %3d%% reset %s\n", r.Category, r.Label, r.Remaining, reset)
	}
}

func cmdDoctor(a *app.App, args []string) error {
	fs := newFlag("doctor", a.Err)
	asJSON := fs.Bool("json", false, "JSON output")
	if err := parseFlex(fs, args, nil); err != nil {
		return err
	}
	checks := a.Doctor()
	if *asJSON {
		return printJSON(a.Out, checks)
	}
	failed := false
	for _, c := range checks {
		fmt.Fprintf(a.Out, "%-8s %-22s %s\n", c.Status, c.Name, c.Detail)
		if c.Status == "fail" {
			failed = true
		}
	}
	if failed {
		return errors.New("doctor found failures")
	}
	return nil
}

func cmdList(a *app.App, args []string) error {
	fs := newFlag("list", a.Err)
	asJSON := fs.Bool("json", false, "JSON output")
	if err := parseFlex(fs, args, nil); err != nil {
		return err
	}
	accounts, cur, err := a.ListAccounts()
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(a.Out, map[string]any{"current": cur, "accounts": accounts})
	}
	if len(accounts) == 0 {
		fmt.Fprintln(a.Out, "no saved accounts")
		return nil
	}
	for i, acc := range accounts {
		mark := " "
		if acc.Alias == cur {
			mark = "*"
		}
		expired := ""
		if acc.ExpiredAt != "" {
			expired = " (expired)"
		}
		fmt.Fprintf(a.Out, "%s %d. %-16s %s%s\n", mark, i+1, acc.Alias, acc.Email, expired)
	}
	return nil
}

func cmdSave(a *app.App, args []string) error {
	fs := newFlag("save", a.Err)
	if err := parseFlex(fs, args, nil); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: agy-slot save NAME")
	}
	return a.SaveAccount(fs.Arg(0))
}

func cmdUse(a *app.App, args []string, next bool) error {
	fs := newFlag("use", a.Err)
	dry := fs.Bool("dry-run", false, "show plan only")
	restart := fs.Bool("restart-app", false, "stop and relaunch desktop app")
	hold := fs.Float64("hold", -1, "hold hours after switch")
	if err := parseFlex(fs, args, map[string]bool{"--hold": true, "-hold": true}); err != nil {
		return err
	}
	name := ""
	if !next {
		if fs.NArg() != 1 {
			return errors.New("usage: agy-slot use NAME [flags]")
		}
		name = fs.Arg(0)
	}
	opts := app.UseOptions{RestartApp: *restart, DryRun: *dry, StartGuardian: true}
	if err := a.Use(name, opts); err != nil {
		return err
	}
	if *hold >= 0 && !*dry {
		v := *hold
		return a.Hold(name, &v)
	}
	return nil
}

func cmdNext(a *app.App, args []string) error {
	fs := newFlag("next", a.Err)
	dry := fs.Bool("dry-run", false, "show plan only")
	restart := fs.Bool("restart-app", false, "restart desktop app")
	hold := fs.Float64("hold", -1, "hold hours after switch")
	if err := parseFlex(fs, args, map[string]bool{"--hold": true, "-hold": true}); err != nil {
		return err
	}
	m, err := store.LoadMeta(a.Paths)
	if err != nil {
		return err
	}
	_, cur, err := a.ListAccounts()
	if err != nil {
		return err
	}
	nxt, err := core.NextName(m, cur)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "next: %s\n", nxt)
	if err := a.Use(nxt, app.UseOptions{RestartApp: *restart, DryRun: *dry, StartGuardian: true}); err != nil {
		return err
	}
	if *hold >= 0 && !*dry {
		v := *hold
		return a.Hold(nxt, &v)
	}
	return nil
}

func cmdHold(a *app.App, args []string) error {
	fs := newFlag("hold", a.Err)
	account := fs.String("account", "", "account name")
	hoursFlag := fs.Float64("hours", -1, "hours")
	if err := parseFlex(fs, args, map[string]bool{"--account": true, "-account": true, "--hours": true, "-hours": true}); err != nil {
		return err
	}
	var hours *float64
	if *hoursFlag >= 0 {
		hours = hoursFlag
	} else if fs.NArg() == 1 {
		var h float64
		if _, err := fmt.Sscan(fs.Arg(0), &h); err != nil {
			return fmt.Errorf("invalid hours: %s", fs.Arg(0))
		}
		hours = &h
	} else if fs.NArg() > 1 {
		return errors.New("usage: agy-slot hold [HOURS] [--account NAME]")
	}
	return a.Hold(*account, hours)
}

func cmdOrder(a *app.App, args []string) error {
	fs := newFlag("order", a.Err)
	show := fs.Bool("show", false, "show order")
	if err := parseFlex(fs, args, nil); err != nil {
		return err
	}
	if *show || fs.NArg() == 0 {
		return a.ShowOrder()
	}
	if err := a.SetOrder(fs.Args()); err != nil {
		return err
	}
	return a.ShowOrder()
}

func cmdMove(a *app.App, args []string) error {
	fs := newFlag("move", a.Err)
	if err := parseFlex(fs, args, nil); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("usage: agy-slot move NAME POSITION")
	}
	pos := 0
	if _, err := fmt.Sscan(fs.Arg(1), &pos); err != nil {
		return fmt.Errorf("invalid position: %s", fs.Arg(1))
	}
	if err := a.MoveAccount(fs.Arg(0), pos); err != nil {
		return err
	}
	return a.ShowOrder()
}

func cmdRename(a *app.App, args []string) error {
	fs := newFlag("rename", a.Err)
	if err := parseFlex(fs, args, nil); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("usage: agy-slot rename OLD NEW")
	}
	return a.RenameAccount(fs.Arg(0), fs.Arg(1))
}

func cmdRemove(a *app.App, args []string) error {
	fs := newFlag("remove", a.Err)
	yes := fs.Bool("yes", false, "confirm removal")
	if err := parseFlex(fs, args, nil); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: agy-slot remove NAME --yes")
	}
	if !*yes {
		return errors.New("remove is destructive; pass --yes")
	}
	return a.RemoveAccount(fs.Arg(0))
}

func cmdUsage(a *app.App, args []string) error {
	fs := newFlag("usage", a.Err)
	all := fs.Bool("all", false, "all accounts")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := parseFlex(fs, args, nil); err != nil {
		return err
	}
	if *all {
		res, err := a.UsageAll()
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(a.Out, res)
		}
		for _, r := range res {
			fmt.Fprintf(a.Out, "%s (%s)\n", r.Name, r.Email)
			if r.Error != "" {
				fmt.Fprintf(a.Out, "  error: %s\n", r.Error)
			} else {
				printUsageRows(a.Out, r.Rows)
			}
		}
		return nil
	}
	rows, err := a.Usage()
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(a.Out, rows)
	}
	printUsageRows(a.Out, rows)
	return nil
}

func cmdWatch(a *app.App, args []string) error {
	fs := newFlag("watch", a.Err)
	once := fs.Bool("once", false, "run one check")
	interval := fs.Int("interval", 0, "minutes")
	threshold := fs.Int("threshold", 0, "percent")
	auto := fs.Bool("auto", false, "enable auto switch for this run")
	if err := parseFlex(fs, args, map[string]bool{"--interval": true, "-interval": true, "--threshold": true, "-threshold": true}); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var autoPtr *bool
	if *auto {
		v := true
		autoPtr = &v
	}
	return a.Watch(ctx, app.WatchOptions{
		Once:         *once,
		IntervalMin:  *interval,
		ThresholdPct: *threshold,
		Auto:         autoPtr,
	})
}

func cmdService(a *app.App, args []string) error {
	if len(args) == 0 {
		args = []string{"status"}
	}
	switch args[0] {
	case "status":
		st, err := a.Service.Status()
		if err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "%s %s active=%v %s\n", a.Service.Kind(), st.Name, st.Active, st.Detail)
		return nil
	case "on":
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if err := a.Service.On(exe); err != nil {
			return err
		}
		fmt.Fprintln(a.Out, "watch service enabled")
		return nil
	case "off":
		if err := a.Service.Off(); err != nil {
			return err
		}
		fmt.Fprintln(a.Out, "watch service disabled")
		return nil
	case "restart":
		if err := a.Service.Restart(); err != nil {
			return err
		}
		fmt.Fprintln(a.Out, "watch service restarted")
		return nil
	default:
		return errors.New("usage: agy-slot service [status|on|off|restart]")
	}
}

func cmdGuard(a *app.App, args []string) error {
	action := "status"
	if len(args) > 0 {
		action = args[0]
	}
	switch action {
	case "status":
		on, marker, err := a.GuardStatus()
		if err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "guard=%v marker=%v\n", on, marker)
		return nil
	case "on":
		return a.SetGuard(true)
	case "off":
		return a.SetGuard(false)
	default:
		return errors.New("usage: agy-slot guard [status|on|off]")
	}
}

func cmdSettingInt(a *app.App, args []string, which string) error {
	fs := newFlag(which, a.Err)
	if err := parseFlex(fs, args, nil); err != nil {
		return err
	}
	s, err := store.LoadSettings(a.Paths)
	if err != nil {
		return err
	}
	if fs.NArg() == 0 {
		if which == "interval" {
			fmt.Fprintf(a.Out, "interval: %d min\n", s.IntervalMin)
		} else {
			fmt.Fprintf(a.Out, "threshold: %d%%\n", s.ThresholdPct)
		}
		return nil
	}
	v := 0
	if _, err := fmt.Sscan(fs.Arg(0), &v); err != nil {
		return fmt.Errorf("invalid value: %s", fs.Arg(0))
	}
	if which == "interval" {
		s.IntervalMin = v
	} else {
		s.ThresholdPct = v
	}
	s.Normalize()
	if err := store.SaveSettings(a.Paths, s); err != nil {
		return err
	}
	if which == "interval" {
		fmt.Fprintf(a.Out, "interval: %d min\n", s.IntervalMin)
	} else {
		fmt.Fprintf(a.Out, "threshold: %d%%\n", s.ThresholdPct)
	}
	return nil
}

func cmdSettingFloat(a *app.App, args []string) error {
	fs := newFlag("holdtime", a.Err)
	if err := parseFlex(fs, args, nil); err != nil {
		return err
	}
	s, err := store.LoadSettings(a.Paths)
	if err != nil {
		return err
	}
	if fs.NArg() == 0 {
		fmt.Fprintf(a.Out, "holdtime: %g h\n", s.HoldHours)
		return nil
	}
	var v float64
	if _, err := fmt.Sscan(fs.Arg(0), &v); err != nil {
		return fmt.Errorf("invalid value: %s", fs.Arg(0))
	}
	s.HoldHours = v
	s.Normalize()
	if err := store.SaveSettings(a.Paths, s); err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "holdtime: %g h\n", s.HoldHours)
	return nil
}

func cmdAudit(a *app.App, args []string) error {
	fs := newFlag("audit", a.Err)
	n := fs.Int("n", 20, "number of events")
	if err := parseFlex(fs, args, map[string]bool{"--n": true, "-n": true}); err != nil {
		return err
	}
	events, err := store.ReadAudit(a.Paths, *n)
	if err != nil {
		return err
	}
	for _, ev := range events {
		fmt.Fprintf(a.Out, "%s %-18s %-16s %-5s %s\n", ev.Time, ev.Action, ev.Account, ev.Result, ev.Reason)
	}
	return nil
}

func cmdFollow(a *app.App, args []string) error {
	fs := newFlag("_follow", a.Err)
	minutes := fs.Int("minutes", 120, "bounded guardian minutes")
	if err := parseFlex(fs, args, map[string]bool{"--minutes": true, "-minutes": true}); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("_follow requires NAME")
	}
	// Internal detached process: log errors to the guardian log.
	a.Err = a.Out
	return a.Follow(fs.Arg(0), time.Duration(*minutes)*time.Minute)
}
