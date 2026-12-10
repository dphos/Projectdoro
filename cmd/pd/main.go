// Command pd is the Projectdoro CLI: timer control, status, report, TUI and
// the internal notify hook the systemd timer calls.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"projectdoro/internal/app"
	"projectdoro/internal/clock"
	"projectdoro/internal/config"
	"projectdoro/internal/notify"
	"projectdoro/internal/report"
	"projectdoro/internal/store"
	"projectdoro/internal/tui"
)

// errUsage marks bad invocations; they exit 2, everything else exits 1.
var errUsage = errors.New("usage")

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	dbFlag, cfgFlag, rest := extractGlobals(args)

	cfgPath := cfgFlag
	if cfgPath == "" {
		cfgPath = config.ConfigPath()
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "pd:", err)
		return 2
	}

	if len(rest) == 0 {
		usage()
		return 2
	}
	switch rest[0] {
	case "help", "-h", "--help":
		usage()
		return 0
	}

	dbPath := config.DBPath(cfg, dbFlag)
	if rest[0] == "config" {
		printConfig(cfg, dbPath)
		return 0
	}

	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "pd:", err)
		return 1
	}
	defer st.Close()

	exe, err := os.Executable()
	if err != nil {
		exe = "pd"
	}

	sched := notify.Scheduler(notify.NoopSchedule{})
	notifier := notify.Notifier(notify.NoopNotifier{})
	if cfg.Notify.Enabled {
		// Carry the paths into the timer so the notify hook opens the same
		// database and config as this process did.
		sched = notify.Systemd{Exe: exe, Args: []string{"--db", dbPath, "--config", cfgPath}}
		notifier = notify.Desktop{Command: cfg.Notify.Command}
	}

	a := &app.App{
		Store:    st,
		Clock:    clock.NewSystem(),
		Sched:    sched,
		Notifier: notifier,
		Cfg:      cfg,
		Warnf: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, "pd: "+format+"\n", args...)
		},
	}

	if err := dispatch(a, rest); err != nil {
		if errors.Is(err, errUsage) {
			fmt.Fprintln(os.Stderr, "pd:", err)
			usage()
			return 2
		}
		fmt.Fprintln(os.Stderr, "pd:", err)
		return 1
	}
	return 0
}

func extractGlobals(args []string) (dbPath, cfgPath string, rest []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--db" && i+1 < len(args):
			dbPath = args[i+1]
			i++
		case strings.HasPrefix(a, "--db="):
			dbPath = strings.TrimPrefix(a, "--db=")
		case a == "--config" && i+1 < len(args):
			cfgPath = args[i+1]
			i++
		case strings.HasPrefix(a, "--config="):
			cfgPath = strings.TrimPrefix(a, "--config=")
		default:
			rest = append(rest, a)
		}
	}
	return dbPath, cfgPath, rest
}

func dispatch(a *app.App, args []string) error {
	// Commands that act on a block must first settle one orphaned by a
	// shutdown, or they would collide with a block that no longer exists
	// (ADR-0008). Reads do this on their own; `end` keeps its explicit --at
	// escape hatch instead of guessing the end time.
	switch args[0] {
	case "start", "pause", "resume", "toggle", "break":
		if _, err := a.Recover(); err != nil {
			return err
		}
	}

	switch args[0] {
	case "start":
		return cmdStart(a, args[1:])
	case "pause":
		return cmdSimple(a, a.Pause)
	case "resume":
		return cmdSimple(a, a.Resume)
	case "toggle":
		return cmdSimple(a, func() (*store.Block, error) {
			b, _, err := a.Toggle()
			return b, err
		})
	case "end":
		return cmdEnd(a, args[1:])
	case "discard":
		return cmdDiscard(a)
	case "break":
		return cmdBreak(a, args[1:])
	case "status":
		return cmdStatus(a, args[1:])
	case "report":
		return cmdReport(a, args[1:])
	case "tui":
		return cmdTUI(a)
	case "project":
		return cmdProject(a, args[1:])
	case "config":
		return nil // handled before the store opens
	case "notify":
		return cmdNotify(a, args[1:])
	default:
		return fmt.Errorf("%w: unknown command %q", errUsage, args[0])
	}
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func cmdStart(a *app.App, args []string) error {
	fs := newFlagSet("start")
	project := fs.String("p", "", "project name (created on first use)")
	target := fs.Int("t", -1, "target in minutes; 0 disables the target")
	pick := fs.Bool("pick", false, "choose the project with the configured picker")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}

	// A block orphaned by a shutdown still holds the slot, but dispatch has
	// already recovered it before this command runs (ADR-0008).

	name := strings.TrimSpace(*project)
	if *pick {
		chosen, err := pickProject(a)
		if err != nil {
			return err
		}
		name = chosen
	}
	if name == "" {
		return fmt.Errorf("%w: start needs -p <project> or --pick", errUsage)
	}

	if _, err := a.Start(name, *target); err != nil {
		return err
	}
	return printLabel(a)
}

func cmdBreak(a *app.App, args []string) error {
	fs := newFlagSet("break")
	target := fs.Int("t", -1, "break length in minutes")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	if _, err := a.StartBreak(*target); err != nil {
		if errors.Is(err, store.ErrBlockActive) {
			return fmt.Errorf("%w (run `pd end` first)", err)
		}
		return err
	}
	return printLabel(a)
}

func cmdSimple(a *app.App, fn func() (*store.Block, error)) error {
	if _, err := fn(); err != nil {
		return err
	}
	return printLabel(a)
}

func cmdEnd(a *app.App, args []string) error {
	fs := newFlagSet("end")
	at := fs.String("at", "", "end time, HH:MM or RFC3339 (required after a reboot)")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}

	var endAt *time.Time
	if *at != "" {
		t, err := parseAt(*at, a.Clock.Now().Local())
		if err != nil {
			return fmt.Errorf("%w: %v", errUsage, err)
		}
		endAt = &t
	}

	b, err := a.End(endAt)
	if err != nil {
		if errors.Is(err, store.ErrBootMismatch) {
			return fmt.Errorf("%w\nthe machine rebooted while this block was running, so the monotonic clock cannot measure it.\n"+
				"declare the end time: pd end --at HH:MM   (or throw it away: pd discard)", err)
		}
		return err
	}
	elapsed, err := a.Elapsed(b)
	if err != nil {
		elapsed = 0
	}
	name := b.ProjectName
	if b.IsBreak() {
		name = "break"
	}
	fmt.Printf("ended %s · %s\n", name, report.Clock(elapsed))
	return nil
}

func cmdDiscard(a *app.App) error {
	b, err := a.Discard()
	if err != nil {
		return err
	}
	name := b.ProjectName
	if b.IsBreak() {
		name = "break"
	}
	fmt.Printf("discarded %s\n", name)
	return nil
}

func cmdNotify(a *app.App, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: notify takes a block id", errUsage)
	}
	return a.FireTarget(args[0])
}

func cmdStatus(a *app.App, args []string) error {
	fs := newFlagSet("status")
	label := fs.Bool("label", false, "single line for Polybar")
	asJSON := fs.Bool("json", false, "machine-readable state")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}

	// Polybar calls this every second: it is the cheapest place to notice a
	// suspend and pause the block at the moment the machine slept.
	if _, err := a.Reconcile(); err != nil {
		return err
	}

	if *label {
		return printLabel(a)
	}

	b, err := a.Active()
	if err != nil {
		return err
	}

	if *asJSON {
		out := statusJSON{Status: "idle"}
		if b != nil {
			out.Status = b.Status
			out.Kind = b.Kind
			out.Project = b.ProjectName
			out.TargetSeconds = b.TargetMs / 1000
			out.StartedAt = b.StartedAt.Local().Format(time.RFC3339)
			if elapsed, err := a.Elapsed(b); err == nil {
				out.ElapsedSeconds = int64(elapsed / time.Second)
			}
		}
		return writeJSON(out)
	}

	g, err := a.Grid(1)
	if err != nil {
		return err
	}
	focus, brk := g.TodayTotals()

	if b == nil {
		fmt.Printf("%s idle · today %s · break %s\n", a.Cfg.Icons.Idle, hmOrZero(focus), hmOrZero(brk))
		return nil
	}

	line, err := a.Describe()
	if err != nil {
		return err
	}
	if elapsed, err := a.Elapsed(b); err != nil {
		fmt.Printf("%s\n", line)
		fmt.Println("unmeasurable since the last reboot: pd end --at HH:MM, or pd discard")
		return nil
	} else {
		status := "started " + b.StartedAt.Local().Format("15:04")
		if b.Status == store.StatusPaused {
			status = "paused"
		}
		fmt.Printf("%s · %s · %s · today %s · break %s\n",
			line, report.Clock(elapsed), status, hmOrZero(focus), hmOrZero(brk))
	}
	return nil
}

type statusJSON struct {
	Status         string `json:"status"`
	Kind           string `json:"kind,omitempty"`
	Project        string `json:"project,omitempty"`
	ElapsedSeconds int64  `json:"elapsed_seconds"`
	TargetSeconds  int64  `json:"target_seconds"`
	StartedAt      string `json:"started_at,omitempty"`
}

func cmdReport(a *app.App, args []string) error {
	fs := newFlagSet("report")
	days := fs.Int("days", a.Cfg.GridDays, "number of days to show")
	asJSON := fs.Bool("json", false, "machine-readable rows")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}

	if *asJSON {
		entries, err := a.Entries(*days)
		if err != nil {
			return err
		}
		rows := make([]entryJSON, 0, len(entries))
		for _, e := range entries {
			kind := "focus"
			if e.Break {
				kind = "break"
			}
			rows = append(rows, entryJSON{
				Project: e.Project,
				Kind:    kind,
				Date:    e.Day.Format("2006-01-02"),
				Minutes: int(e.Duration.Round(time.Minute) / time.Minute),
			})
		}
		return writeJSON(rows)
	}

	g, err := a.Grid(*days)
	if err != nil {
		return err
	}
	if len(g.Days) > 0 {
		fmt.Printf("%s → %s\n\n", g.Days[0].Format("2006-01-02"), g.Days[len(g.Days)-1].Format("2006-01-02"))
	}
	fmt.Print(report.Render(g))
	return nil
}

type entryJSON struct {
	Project string `json:"project"`
	Kind    string `json:"kind"`
	Date    string `json:"date"`
	Minutes int    `json:"minutes"`
}

func cmdTUI(a *app.App) error {
	p := tea.NewProgram(tui.New(a, a.Cfg.GridDays), tea.WithAltScreen())
	_, err := p.Run()
	return err
}

func cmdProject(a *app.App, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: project needs ls, rename, archive or unarchive", errUsage)
	}
	switch args[0] {
	case "ls", "list":
		projects, err := a.Store.Projects(true)
		if err != nil {
			return err
		}
		if len(projects) == 0 {
			fmt.Println("no projects yet")
			return nil
		}
		for _, p := range projects {
			if p.Archived {
				fmt.Printf("%s (archived)\n", p.Name)
			} else {
				fmt.Println(p.Name)
			}
		}
		return nil
	case "rename":
		if len(args) != 3 {
			return fmt.Errorf("%w: project rename <old> <new>", errUsage)
		}
		return a.Store.RenameProject(args[1], args[2])
	case "archive":
		if len(args) != 2 {
			return fmt.Errorf("%w: project archive <name>", errUsage)
		}
		return a.Store.SetArchived(args[1], true)
	case "unarchive":
		if len(args) != 2 {
			return fmt.Errorf("%w: project unarchive <name>", errUsage)
		}
		return a.Store.SetArchived(args[1], false)
	default:
		return fmt.Errorf("%w: unknown project command %q", errUsage, args[0])
	}
}

func printLabel(a *app.App) error {
	line, err := a.Describe()
	if err != nil {
		return err
	}
	fmt.Println(line)
	return nil
}

func printConfig(cfg config.Config, dbPath string) {
	file := cfg.File
	if file == "" {
		file = "(defaults)"
	}
	fmt.Printf("config        %s\n", file)
	fmt.Printf("database      %s\n", dbPath)
	fmt.Printf("target        %d min\n", cfg.Target)
	fmt.Printf("break_target  %d min\n", cfg.BreakTarget)
	fmt.Printf("auto_advance  %t\n", cfg.AutoAdvance)
	fmt.Printf("grid_days     %d\n", cfg.GridDays)
	fmt.Printf("picker        %s\n", cfg.Picker)
	fmt.Printf("notify        enabled=%t events=%s command=%q\n",
		cfg.Notify.Enabled, strings.Join(cfg.Notify.Events, ","), cfg.Notify.Command)
	fmt.Printf("icons         idle=%s running=%s paused=%s overtime=%s break=%s\n",
		cfg.Icons.Idle, cfg.Icons.Running, cfg.Icons.Paused, cfg.Icons.Overtime, cfg.Icons.Break)
}

func pickProject(a *app.App) (string, error) {
	projects, err := a.Store.Projects(false)
	if err != nil {
		return "", err
	}
	names := make([]string, len(projects))
	for i, p := range projects {
		names[i] = p.Name
	}

	cmd := exec.Command("sh", "-c", a.Cfg.Picker)
	cmd.Stdin = strings.NewReader(strings.Join(names, "\n"))
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return "", errors.New("cancelled")
		}
		return "", fmt.Errorf("picker %q: %w", a.Cfg.Picker, err)
	}
	name := strings.TrimSpace(string(out))
	if name == "" {
		return "", errors.New("cancelled")
	}
	return name, nil
}

// parseAt accepts a clock time (today, or yesterday if that is still in the
// future) or an explicit date.
func parseAt(s string, now time.Time) (time.Time, error) {
	loc := now.Location()
	for _, layout := range []string{"15:04", "15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			out := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), t.Second(), 0, loc)
			if out.After(now) {
				out = out.AddDate(0, 0, -1)
			}
			return out.UTC(), nil
		}
	}
	for _, layout := range []string{"2006-01-02 15:04", "2006-01-02T15:04", time.RFC3339} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot parse %q (use HH:MM or an ISO timestamp)", s)
}

func writeJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func hmOrZero(d time.Duration) string {
	if d < time.Minute {
		return "0:00"
	}
	return report.HM(d)
}

func usage() {
	fmt.Fprint(os.Stderr, `pd — pomodoro time tracking per project

  pd start -p <project> [-t <minutes>] [--pick]
  pd pause | pd resume | pd toggle
  pd end [--at <HH:MM|ISO>]
  pd discard
  pd break [-t <minutes>]
  pd status [--label] [--json]
  pd report [--days N] [--json]
  pd tui
  pd project ls | rename <old> <new> | archive <name> | unarchive <name>
  pd config
  pd notify <block-id>          (internal, used by the systemd timer)

Global flags: --db <path>  --config <path>
`)
}
