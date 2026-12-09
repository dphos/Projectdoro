// Package app holds the use cases: one function per thing the user asks for,
// wiring the store, the clock, the timer scheduler and the notifier together.
package app

import (
	"errors"
	"fmt"
	"time"

	"projectdoro/internal/clock"
	"projectdoro/internal/config"
	"projectdoro/internal/notify"
	"projectdoro/internal/report"
	"projectdoro/internal/store"
)

// App is the composed application.
type App struct {
	Store    *store.Store
	Clock    clock.Clock
	Sched    notify.Scheduler
	Notifier notify.Notifier
	Cfg      config.Config
	// Warnf receives non-fatal problems, such as a timer that could not be
	// scheduled. A block is still valid without its timer.
	Warnf func(format string, args ...any)
}

func (a *App) warn(format string, args ...any) {
	if a.Warnf != nil {
		a.Warnf(format, args...)
	}
}

func (a *App) eventOn(name string) bool {
	if !a.Cfg.Notify.Enabled {
		return false
	}
	for _, e := range a.Cfg.Notify.Events {
		if e == name {
			return true
		}
	}
	return false
}

func minutes(n int) time.Duration { return time.Duration(n) * time.Minute }

// targetGrace absorbs timer jitter: a target that fires within this window of
// the real elapsed time counts as due.
const targetGrace = 2 * time.Second

// Start begins a focus block. targetMin is -1 to use the configured default.
func (a *App) Start(project string, targetMin int) (*store.Block, error) {
	target := a.Cfg.Target
	if targetMin >= 0 {
		target = targetMin
	}
	b, err := a.Store.StartBlock(store.KindFocus, project, minutes(target).Milliseconds(), a.Clock)
	if err != nil {
		return nil, err
	}
	a.afterStart(b)
	return b, nil
}

// StartBreak begins a break. targetMin is -1 to use the configured default.
func (a *App) StartBreak(targetMin int) (*store.Block, error) {
	target := a.Cfg.BreakTarget
	if targetMin >= 0 {
		target = targetMin
	}
	b, err := a.Store.StartBlock(store.KindBreak, "", minutes(target).Milliseconds(), a.Clock)
	if err != nil {
		return nil, err
	}
	a.afterStart(b)
	return b, nil
}

func (a *App) afterStart(b *store.Block) {
	if b.TargetMs > 0 {
		a.schedule(b, time.Duration(b.TargetMs)*time.Millisecond)
	}
	title, body := startMessage(b)
	if a.eventOn("start") {
		if err := a.Notifier.Send(title, body); err != nil {
			a.warn("%v", err)
		}
	}
}

func startMessage(b *store.Block) (string, string) {
	if b.IsBreak() {
		return "Break started", breakBody(b)
	}
	return "Focus block started", fmt.Sprintf("%s%s", b.ProjectName, targetSuffix(b))
}

func breakBody(b *store.Block) string {
	if b.TargetMs <= 0 {
		return "break"
	}
	return report.Human(time.Duration(b.TargetMs) * time.Millisecond)
}

func targetSuffix(b *store.Block) string {
	if b.TargetMs <= 0 {
		return ""
	}
	return " · " + report.Human(time.Duration(b.TargetMs)*time.Millisecond)
}

func (a *App) schedule(b *store.Block, after time.Duration) {
	unit := notify.UnitFor(b.ID)
	if err := a.Sched.Schedule(unit, after, b.ID); err != nil {
		a.warn("could not schedule notification: %v", err)
		return
	}
	if err := a.Store.SetTimerUnit(b.ID, unit); err != nil {
		a.warn("could not record timer: %v", err)
	}
}

func (a *App) cancel(b *store.Block) {
	if b == nil || b.TimerUnit == "" {
		return
	}
	if err := a.Sched.Cancel(b.TimerUnit); err != nil {
		a.warn("could not cancel notification: %v", err)
	}
	if err := a.Store.SetTimerUnit(b.ID, ""); err != nil {
		a.warn("could not clear timer: %v", err)
	}
}

// Active returns the running or paused block, or nil.
func (a *App) Active() (*store.Block, error) { return a.Store.ActiveBlock() }

// Elapsed measures a block's duration so far.
func (a *App) Elapsed(b *store.Block) (time.Duration, error) {
	spans, err := a.Store.Spans(b.ID)
	if err != nil {
		return 0, err
	}
	var total time.Duration
	for _, sp := range spans {
		d, err := sp.Duration(a.Clock)
		if err != nil {
			return total, err
		}
		total += d
	}
	return total, nil
}

// Pause stops measuring the active block.
func (a *App) Pause() (*store.Block, error) {
	b, err := a.active()
	if err != nil {
		return nil, err
	}
	if err := a.Store.Pause(b.ID, a.Clock); err != nil {
		return nil, err
	}
	a.cancel(b)
	if a.eventOn("pause") {
		_ = a.Notifier.Send("Paused", a.describe(b))
	}
	return b, nil
}

// Resume continues a paused block and re-arms the target timer.
func (a *App) Resume() (*store.Block, error) {
	b, err := a.active()
	if err != nil {
		return nil, err
	}
	if err := a.Store.Resume(b.ID, a.Clock); err != nil {
		return nil, err
	}
	if b.TargetMs > 0 {
		elapsed, err := a.Elapsed(b)
		if err == nil {
			remaining := time.Duration(b.TargetMs)*time.Millisecond - elapsed
			if remaining > 0 {
				a.schedule(b, remaining)
			}
		}
	}
	if a.eventOn("resume") {
		_ = a.Notifier.Send("Resumed", a.describe(b))
	}
	return b, nil
}

// Toggle pauses a running block and resumes a paused one.
func (a *App) Toggle() (*store.Block, bool, error) {
	b, err := a.active()
	if err != nil {
		return nil, false, err
	}
	if b.Status == store.StatusRunning {
		out, err := a.Pause()
		return out, false, err
	}
	out, err := a.Resume()
	return out, true, err
}

// End closes the active block. at is required only when the machine rebooted
// while the block was running.
func (a *App) End(at *time.Time) (*store.Block, error) {
	b, err := a.active()
	if err != nil {
		return nil, err
	}
	if err := a.Store.End(b.ID, at, a.Clock); err != nil {
		return nil, err
	}
	a.cancel(b)
	return b, nil
}

// Discard throws away the active block.
func (a *App) Discard() (*store.Block, error) {
	b, err := a.active()
	if err != nil {
		return nil, err
	}
	a.cancel(b)
	if err := a.Store.Discard(b.ID); err != nil {
		return nil, err
	}
	return b, nil
}

func (a *App) active() (*store.Block, error) {
	b, err := a.Store.ActiveBlock()
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, store.ErrNoActiveBlock
	}
	return b, nil
}

// Entries loads blocks inside the window ending today and reduces them to grid
// entries.
func (a *App) Entries(days int) ([]report.Entry, error) {
	return a.entries(a.Clock.Now(), days)
}

func (a *App) entries(end time.Time, days int) ([]report.Entry, error) {
	from := end.AddDate(0, 0, -(days + 2))
	blocks, err := a.Store.BlocksSince(from)
	if err != nil {
		return nil, err
	}
	projects, err := a.Store.Projects(true)
	if err != nil {
		return nil, err
	}
	archived := make(map[string]bool, len(projects))
	for _, p := range projects {
		archived[p.Name] = p.Archived
	}

	out := make([]report.Entry, 0, len(blocks))
	for _, bd := range blocks {
		d, err := bd.Duration(a.Clock)
		if err != nil {
			continue // unmeasurable history is skipped, never guessed
		}
		if d == 0 {
			continue
		}
		out = append(out, report.Entry{
			Project:  bd.ProjectName,
			Archived: archived[bd.ProjectName],
			Break:    bd.IsBreak(),
			Day:      bd.StartedAt.Local(),
			Duration: d,
		})
	}
	return out, nil
}

// Grid builds the report table for the last days days.
func (a *App) Grid(days int) (report.Grid, error) {
	return a.GridEnding(days, a.Clock.Now())
}

// GridEnding builds the table for the days days ending at end, which is how
// the TUI scrolls back in time.
func (a *App) GridEnding(days int, end time.Time) (report.Grid, error) {
	entries, err := a.entries(end, days)
	if err != nil {
		return report.Grid{}, err
	}
	return report.Build(entries, days, end), nil
}

// Describe renders the label line for the current state.
func (a *App) Describe() (string, error) {
	b, err := a.Store.ActiveBlock()
	if err != nil {
		return "", err
	}
	if b == nil {
		return report.Label(a.Cfg, nil, 0, nil), nil
	}
	elapsed, err := a.Elapsed(b)
	return report.Label(a.Cfg, b, elapsed, err), nil
}

func (a *App) describe(b *store.Block) string {
	elapsed, err := a.Elapsed(b)
	return report.Label(a.Cfg, b, elapsed, err)
}

// FireTarget notifies the target once, tolerating a timer that fires early or
// late: an early call reschedules, a late one notifies.
func (a *App) FireTarget(blockID string) error {
	b, err := a.Store.Block(blockID)
	if err != nil {
		if errors.Is(err, store.ErrBlockNotFound) {
			return nil
		}
		return err
	}
	if b.Status != store.StatusRunning || b.TargetMs <= 0 || b.NotifiedAt != nil {
		return nil
	}
	elapsed, err := a.Elapsed(b)
	if err != nil {
		return nil
	}
	target := time.Duration(b.TargetMs) * time.Millisecond
	// Timers can fire a fraction of a second early; do not let that turn into
	// a reschedule loop.
	if elapsed < target-targetGrace {
		a.schedule(b, target-elapsed)
		return nil
	}

	title, body := "Focus block complete", fmt.Sprintf("%s · %s", b.ProjectName, report.Human(target))
	if b.IsBreak() {
		title, body = "Break over", report.Human(target)
	}
	if a.eventOn("target") {
		if err := a.Notifier.Send(title, body); err != nil {
			return err
		}
	}
	return a.Store.MarkNotified(b.ID, a.Clock.Now())
}
