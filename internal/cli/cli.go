package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tobony/agy-slot/internal/app"
	"github.com/tobony/agy-slot/internal/core"
	"github.com/tobony/agy-slot/internal/store"
)

// Exit codes.
const (
	ExitOK    = 0
	ExitError = 1 // the operation failed
	ExitUsage = 2 // bad command line; nothing was attempted
)

// usageError marks a command-line mistake (exit code 2).
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error {
	return &usageError{msg: fmt.Sprintf(format, args...)}
}

func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printHelp(stdout)
		return ExitOK
	}
	cmd := args[0]
	rest := args[1:]
	if cmd == "help" || cmd == "-h" || cmd == "--help" {
		printHelp(stdout)
		return ExitOK
	}
	if cmd == "version" || cmd == "--version" {
		fmt.Fprintf(stdout, "agy-slot %s\n", core.Version)
		return ExitOK
	}
	run, ok := commands[cmd]
	if !ok {
		fmt.Fprintf(stderr, "unknown command: %s\n", cmd)
		printHelp(stderr)
		return ExitUsage
	}
	// Per-command help must not create state or probe the keyring.
	for _, a := range rest {
		if a == "--" {
			break
		}
		if a == "-h" || a == "--help" || a == "-help" {
			printHelp(stdout)
			return ExitOK
		}
	}
	a, err := newApp()
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return ExitError
	}
	a.Out = stdout
	a.Err = stderr

	runErr := run(a, rest)
	if runErr == nil {
		return ExitOK
	}
	var ue *usageError
	if errors.As(runErr, &ue) {
		fmt.Fprintln(stderr, "usage error:", runErr)
		fmt.Fprintln(stderr, "run `agy-slot help` for the command list")
		return ExitUsage
	}
	fmt.Fprintln(stderr, "error:", runErr)
	return ExitError
}

// newApp builds the application from the environment; tests replace it.
var newApp = func() (*app.App, error) { return app.New(store.DefaultPaths(), "") }

var commands = map[string]func(*app.App, []string) error{
	"status":    cmdStatus,
	"doctor":    cmdDoctor,
	"list":      cmdList,
	"login":     cmdLogin,
	"save":      cmdSave,
	"use":       func(a *app.App, args []string) error { return cmdUse(a, args, false) },
	"next":      func(a *app.App, args []string) error { return cmdUse(a, args, true) },
	"hold":      cmdHold,
	"resume":    cmdResume,
	"order":     cmdOrder,
	"move":      cmdMove,
	"rename":    cmdRename,
	"remove":    cmdRemove,
	"usage":     cmdUsage,
	"reload":    cmdReload,
	"watch":     cmdWatch,
	"service":   cmdService,
	"guard":     cmdGuard,
	"interval":  func(a *app.App, args []string) error { return cmdSettingInt(a, args, "interval") },
	"threshold": func(a *app.App, args []string) error { return cmdSettingInt(a, args, "threshold") },
	"holdtime":  cmdSettingFloat,
	"audit":     cmdAudit,
	"_follow":   cmdFollow,
}

func printHelp(w io.Writer) {
	fmt.Fprint(w, `agy-slot: Antigravity account session manager

Usage:
  agy-slot status [-q] [--json]
  agy-slot doctor [--json]
  agy-slot list [--json]
  agy-slot login NAME [--no-browser]
  agy-slot save NAME
  agy-slot use NAME [--dry-run] [--restart-app] [--hold HOURS] [--discard-current] [--no-reload-runtime]
  agy-slot next [--dry-run] [--restart-app] [--hold HOURS] [--discard-current] [--no-reload-runtime]
  agy-slot reload [--dry-run]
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
  AGY_SLOT_PASEO=/path/to/paseo
  AGY_SLOT_HOME=/path

Exit status:
  0  success
  1  the operation failed (details on stderr)
  2  invalid command line; nothing was changed
`)
}

func newFlag(name string, _ io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	// Errors are reported once by Run; silence the package's own printing.
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	return fs
}

type boolFlag interface{ IsBoolFlag() bool }

// parseFlex accepts flags before or after positional arguments. Which flags
// take a value is derived from the FlagSet itself. Arguments that look like
// negative numbers and anything after "--" are positional. Parse problems
// come back as usage errors.
func parseFlex(fs *flag.FlagSet, args []string) error {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		name := strings.TrimLeft(a, "-")
		hasValue := false
		if j := strings.IndexByte(name, '='); j >= 0 {
			name, hasValue = name[:j], true
		}
		f := fs.Lookup(name)
		if f == nil {
			if _, err := strconv.ParseFloat(a, 64); err == nil {
				pos = append(pos, a)
				continue
			}
			return usagef("unknown flag %s for %s", a, fs.Name())
		}
		flags = append(flags, a)
		if bf, ok := f.Value.(boolFlag); ok && bf.IsBoolFlag() {
			continue
		}
		if !hasValue {
			if i+1 >= len(args) {
				return usagef("flag %s needs a value", a)
			}
			i++
			flags = append(flags, args[i])
		}
	}
	// The "--" keeps positionals such as "-1" away from the flag parser.
	if err := fs.Parse(append(append(flags, "--"), pos...)); err != nil {
		return usagef("%v", err)
	}
	return nil
}

func wantArgs(fs *flag.FlagSet, n int, usage string) error {
	if fs.NArg() != n {
		return usagef("usage: agy-slot %s", usage)
	}
	return nil
}

func parseIntArg(what, s string, lo, hi int) (int, error) {
	v, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, usagef("invalid %s %q: not a whole number", what, s)
	}
	if v < lo || v > hi {
		return 0, usagef("invalid %s %d: must be between %d and %d", what, v, lo, hi)
	}
	return v, nil
}

func parseHoursArg(what, s string) (float64, error) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, usagef("invalid %s %q: not a number", what, s)
	}
	if v < 0 || v > maxHours {
		return 0, usagef("invalid %s %g: must be between 0 and %d", what, v, maxHours)
	}
	return v, nil
}

const maxHours = 720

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
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	if err := wantArgs(fs, 0, "status [flags]"); err != nil {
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
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	if err := wantArgs(fs, 0, "doctor [flags]"); err != nil {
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
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	if err := wantArgs(fs, 0, "list [flags]"); err != nil {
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
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	if err := wantArgs(fs, 1, "save NAME"); err != nil {
		return err
	}
	return a.SaveAccount(fs.Arg(0))
}

func cmdLogin(a *app.App, args []string) error {
	fs := newFlag("login", a.Err)
	noBrowser := fs.Bool("no-browser", false, "print the sign-in URL instead of opening a browser")
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	if err := wantArgs(fs, 1, "login NAME [--no-browser]"); err != nil {
		return err
	}
	return a.Login(fs.Arg(0), app.LoginOptions{NoBrowser: *noBrowser})
}

func cmdReload(a *app.App, args []string) error {
	fs := newFlag("reload", a.Err)
	dry := fs.Bool("dry-run", false, "show what would be reloaded")
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	if err := wantArgs(fs, 0, "reload [--dry-run]"); err != nil {
		return err
	}
	rep := a.ReloadRuntime(context.Background(), *dry)
	for _, act := range rep.Actions {
		fmt.Fprintf(a.Out, "runtime: %s %s (%s)\n", act.Component, act.Action, act.Detail)
	}
	for _, w := range rep.Warnings {
		fmt.Fprintf(a.Err, "warning: runtime reload: %s\n", w)
	}
	if len(rep.Actions) == 0 && len(rep.Warnings) == 0 {
		fmt.Fprintln(a.Out, "runtime: nothing to reload")
	}
	return nil
}

func cmdUse(a *app.App, args []string, next bool) error {
	cmd := "use"
	if next {
		cmd = "next"
	}
	fs := newFlag(cmd, a.Err)
	dry := fs.Bool("dry-run", false, "show plan only")
	restart := fs.Bool("restart-app", false, "stop and relaunch desktop app")
	discard := fs.Bool("discard-current", false, "allow replacing a login that is not saved")
	noReload := fs.Bool("no-reload-runtime", false, "do not reload agy server or Paseo agents")
	holdStr := fs.String("hold", "", "hold hours after switch")
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	// Validate everything before the switch so a bad --hold cannot fail
	// after the account has already changed.
	var hold *float64
	if *holdStr != "" {
		v, err := parseHoursArg("--hold", *holdStr)
		if err != nil {
			return err
		}
		hold = &v
	}
	var name string
	if next {
		if err := wantArgs(fs, 0, "next [flags]"); err != nil {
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
		if name, err = core.NextName(m, cur); err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "next: %s\n", name)
	} else {
		if err := wantArgs(fs, 1, "use NAME [flags]"); err != nil {
			return err
		}
		name = fs.Arg(0)
	}
	s, err := store.LoadSettings(a.Paths)
	if err != nil {
		return err
	}
	opts := app.UseOptions{RestartApp: *restart, DryRun: *dry, StartGuardian: true, DiscardCurrent: *discard, ReloadRuntime: s.ReloadRuntime && !*noReload}
	if err := a.Use(name, opts); err != nil {
		return err
	}
	if hold != nil && !*dry {
		return a.Hold(name, hold)
	}
	return nil
}

func cmdResume(a *app.App, args []string) error {
	fs := newFlag("resume", a.Err)
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	if err := wantArgs(fs, 0, "resume"); err != nil {
		return err
	}
	return a.Resume()
}

func cmdHold(a *app.App, args []string) error {
	fs := newFlag("hold", a.Err)
	account := fs.String("account", "", "account name")
	hoursFlag := fs.String("hours", "", "hours")
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	raw := *hoursFlag
	switch {
	case fs.NArg() > 1, fs.NArg() == 1 && raw != "":
		return usagef("usage: agy-slot hold [HOURS] [--account NAME]")
	case fs.NArg() == 1:
		raw = fs.Arg(0)
	}
	var hours *float64
	if raw != "" {
		h, err := parseHoursArg("hours", raw)
		if err != nil {
			return err
		}
		hours = &h
	}
	return a.Hold(*account, hours)
}

func cmdOrder(a *app.App, args []string) error {
	fs := newFlag("order", a.Err)
	show := fs.Bool("show", false, "show order")
	if err := parseFlex(fs, args); err != nil {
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
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "move NAME POSITION"); err != nil {
		return err
	}
	pos, err := parseIntArg("position", fs.Arg(1), 1, 100000)
	if err != nil {
		return err
	}
	if err := a.MoveAccount(fs.Arg(0), pos); err != nil {
		return err
	}
	return a.ShowOrder()
}

func cmdRename(a *app.App, args []string) error {
	fs := newFlag("rename", a.Err)
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "rename OLD NEW"); err != nil {
		return err
	}
	return a.RenameAccount(fs.Arg(0), fs.Arg(1))
}

func cmdRemove(a *app.App, args []string) error {
	fs := newFlag("remove", a.Err)
	yes := fs.Bool("yes", false, "confirm removal")
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	if err := wantArgs(fs, 1, "remove NAME --yes"); err != nil {
		return err
	}
	if !*yes {
		return usagef("remove deletes the stored login for %s; pass --yes to confirm", fs.Arg(0))
	}
	return a.RemoveAccount(fs.Arg(0))
}

func cmdUsage(a *app.App, args []string) error {
	fs := newFlag("usage", a.Err)
	all := fs.Bool("all", false, "all accounts")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	if err := wantArgs(fs, 0, "usage [flags]"); err != nil {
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
	intervalStr := fs.String("interval", "", "minutes")
	thresholdStr := fs.String("threshold", "", "percent")
	auto := fs.Bool("auto", false, "enable auto switch for this run")
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	if err := wantArgs(fs, 0, "watch [--once] [--interval MIN] [--threshold PCT] [--auto]"); err != nil {
		return err
	}
	opts := app.WatchOptions{Once: *once}
	if *intervalStr != "" {
		v, err := parseIntArg("--interval", *intervalStr, 1, 1440)
		if err != nil {
			return err
		}
		opts.IntervalMin = v
	}
	if *thresholdStr != "" {
		v, err := parseIntArg("--threshold", *thresholdStr, 0, 99)
		if err != nil {
			return err
		}
		opts.Threshold = &v
	}
	if *auto {
		v := true
		opts.Auto = &v
	}
	// Handle SIGINT/SIGTERM ourselves: the loop stops between checks, so a
	// service stop never kills the process in the middle of a switch.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return a.Watch(ctx, opts)
}

func subcommand(args []string, usage string) (string, error) {
	switch len(args) {
	case 0:
		return "status", nil
	case 1:
		return args[0], nil
	}
	return "", usagef("usage: agy-slot %s", usage)
}

func cmdService(a *app.App, args []string) error {
	const usage = "service [status|on|off|restart]"
	action, err := subcommand(args, usage)
	if err != nil {
		return err
	}
	switch action {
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
		return usagef("usage: agy-slot %s", usage)
	}
}

func cmdGuard(a *app.App, args []string) error {
	action, err := subcommand(args, "guard [status|on|off]")
	if err != nil {
		return err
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
		return usagef("usage: agy-slot guard [status|on|off]")
	}
}

func cmdSettingInt(a *app.App, args []string, which string) error {
	fs := newFlag(which, a.Err)
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	show := func(s core.Settings) {
		if which == "interval" {
			fmt.Fprintf(a.Out, "interval: %d min\n", s.IntervalMin)
		} else {
			fmt.Fprintf(a.Out, "threshold: %d%%\n", s.ThresholdPct)
		}
	}
	if fs.NArg() == 0 {
		s, err := store.LoadSettings(a.Paths)
		if err != nil {
			return err
		}
		show(s)
		return nil
	}
	if fs.NArg() != 1 {
		return usagef("usage: agy-slot %s [VALUE]", which)
	}
	lo, hi := 0, 99
	if which == "interval" {
		lo, hi = 1, 1440
	}
	v, err := parseIntArg(which, fs.Arg(0), lo, hi)
	if err != nil {
		return err
	}
	s, err := a.UpdateSettings(func(s *core.Settings) {
		if which == "interval" {
			s.IntervalMin = v
		} else {
			s.ThresholdPct = v
		}
	})
	if err != nil {
		return err
	}
	show(s)
	return nil
}

func cmdSettingFloat(a *app.App, args []string) error {
	fs := newFlag("holdtime", a.Err)
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		s, err := store.LoadSettings(a.Paths)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "holdtime: %g h\n", s.HoldHours)
		return nil
	}
	if fs.NArg() != 1 {
		return usagef("usage: agy-slot holdtime [HOURS]")
	}
	v, err := parseHoursArg("holdtime", fs.Arg(0))
	if err != nil {
		return err
	}
	s, err := a.UpdateSettings(func(s *core.Settings) { s.HoldHours = v })
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "holdtime: %g h\n", s.HoldHours)
	return nil
}

func cmdAudit(a *app.App, args []string) error {
	fs := newFlag("audit", a.Err)
	nStr := fs.String("n", "20", "number of events")
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	if err := wantArgs(fs, 0, "audit [-n N]"); err != nil {
		return err
	}
	n, err := parseIntArg("-n", *nStr, 1, 100000)
	if err != nil {
		return err
	}
	events, err := store.ReadAudit(a.Paths, n)
	if err != nil {
		return err
	}
	for _, ev := range events {
		fmt.Fprintf(a.Out, "%s %-18s %-16s %-7s %s\n", ev.Time, ev.Action, ev.Account, ev.Result, ev.Reason)
	}
	return nil
}

func cmdFollow(a *app.App, args []string) error {
	fs := newFlag("_follow", a.Err)
	minutes := fs.Int("minutes", 0, "bound in minutes (0 = guardian_minutes setting)")
	if err := parseFlex(fs, args); err != nil {
		return err
	}
	if err := wantArgs(fs, 1, "_follow NAME"); err != nil {
		return err
	}
	// Internal detached process: errors go to the guardian log.
	a.Err = a.Out
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return a.Follow(ctx, fs.Arg(0), time.Duration(*minutes)*time.Minute)
}
