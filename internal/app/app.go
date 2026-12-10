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

// suspendTolerance is how far boot time must outrun monotonic time before we
// call it a suspend. Both readings are exact, so this only guards against a
// pathological clock source.
const suspendTolerance = 5 * time.Second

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

// Recover closes a block orphaned by an unclean shutdown. A running block whose
// open span belongs to another boot cannot be measured, so it ends at the last
// read recorded on that span (ADR-0008). It returns the recovered block, or nil
// when there was nothing to do.
func (a *App) Recover() (*store.Block, error) {
	b, err := a.Store.ActiveBlock()
	if err != nil || b == nil || b.Status != store.StatusRunning {
		return nil, err
	}
	sp, err := a.Store.OpenSpan(b.ID)
	if err != nil || sp == nil || sp.BootID == a.Clock.BootID() {
		return nil, err
	}
	at := sp.StartWall
	if sp.LastSeen != nil {
		at = *sp.LastSeen
	}
	if err := a.Store.End(b.ID, &at, a.Clock); err != nil {
		return nil, err
	}
	a.cancel(b)
	if a.eventOn("recover") {
		dur, err := a.Elapsed(b)
		if err != nil {
			dur = at.Sub(sp.StartWall)
		}
		_ = a.Notifier.Send("Recovered after reboot",
			fmt.Sprintf("%s · %s", b.ProjectName, report.Human(dur)))
	}
	return b, nil
}

// Reconcile repairs state that time has moved past. Today that means a
// suspend: a running block is paused at the moment the machine slept, so the
// user must resume deliberately (ADR-0006). Every entry point that can observe
// time calls this before it trusts the block, so a timer firing just after
// resume cannot advance a block that was actually asleep. The cycle transition
// (ADR-0007) will hang off the same hook, after this step.
func (a *App) Reconcile() (*store.Block, error) {
	// Recovery goes first: the heartbeat below must never move last_seen on a
	// span from another boot, or the orphan would be closed at "now" and the
	// downtime would be booked as work.
	if _, err := a.Recover(); err != nil {
		return nil, err
	}
	b, err := a.Store.ActiveBlock()
	if err != nil || b == nil {
		return b, err
	}
	if b.Status != store.StatusRunning {
		return b, nil
	}
	if err := a.Store.Heartbeat(b.ID, a.Clock.Now()); err != nil {
		a.warn("could not record liveness: %v", err)
	}

	// A block that slept is paused where it slept, before any target or cycle
	// decision: its late timer must not advance a block that was asleep.
	if gap, err := a.Store.SuspendGap(b.ID, a.Clock); err == nil && gap >= suspendTolerance {
		return a.pauseForSuspend(b)
	}

	// A block past its target hands over to the next block in the cycle.
	if a.Cfg.AutoAdvance && b.TargetMs > 0 {
		if elapsed, err := a.Elapsed(b); err == nil && elapsed >= time.Duration(b.TargetMs)*time.Millisecond {
			return a.advance(b)
		}
	}
	return b, nil
}

func (a *App) pauseForSuspend(b *store.Block) (*store.Block, error) {
	if err := a.Store.Pause(b.ID, a.Clock); err != nil {
		if errors.Is(err, store.ErrBootMismatch) {
			return b, nil
		}
		return b, err
	}
	a.cancel(b)
	paused, err := a.Store.Block(b.ID)
	if err != nil {
		return b, nil
	}
	if a.eventOn("suspend") {
		_ = a.Notifier.Send("Paused during suspend", a.describe(paused))
	}
	return paused, nil
}

// advance ends the block at its exact target and starts the next one. The cut
// and the new block share a transaction so the cycle never shows an idle gap.
func (a *App) advance(b *store.Block) (*store.Block, error) {
	next := a.nextBlock(b)
	nb, err := a.Store.AdvanceToTarget(b.ID, b.TargetMs, next, a.Clock)
	if err != nil {
		if errors.Is(err, store.ErrTargetNotReached) {
			return b, nil
		}
		return b, err
	}
	a.cancel(b)
	a.notifyTarget(b)
	if nb != nil {
		a.schedule(nb, time.Duration(nb.TargetMs)*time.Millisecond)
	}
	return nb, nil
}

// nextBlock is the block a cycle transition opens: a break after focus, the
// same project's focus after a break, and nothing when the cycle is disabled.
func (a *App) nextBlock(b *store.Block) *store.NextBlock {
	if b.IsBreak() {
		if a.Cfg.Target <= 0 {
			return nil
		}
		p, ok, err := a.Store.ProjectBeforeBlock(b.ID, b.StartedAt)
		if err != nil || !ok {
			return nil
		}
		return &store.NextBlock{
			Kind: store.KindFocus, ProjectID: p.ID, ProjectName: p.Name,
			TargetMs: minutes(a.Cfg.Target).Milliseconds(),
		}
	}
	if a.Cfg.BreakTarget <= 0 {
		return nil
	}
	return &store.NextBlock{Kind: store.KindBreak, TargetMs: minutes(a.Cfg.BreakTarget).Milliseconds()}
}

// notifyTarget announces a block that reached its target exactly once, whether
// the timer fired or a read reconciled the transition first.
func (a *App) notifyTarget(b *store.Block) {
	if b.NotifiedAt != nil {
		return
	}
	target := time.Duration(b.TargetMs) * time.Millisecond
	title, body := "Focus block complete", fmt.Sprintf("%s · %s", b.ProjectName, report.Human(target))
	if b.IsBreak() {
		title, body = "Break over", report.Human(target)
	}
	if a.eventOn("target") {
		if err := a.Notifier.Send(title, body); err != nil {
			a.warn("%v", err)
			return
		}
	}
	if err := a.Store.MarkNotified(b.ID, a.Clock.Now()); err != nil {
		a.warn("%v", err)
	}
}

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
		g, err := a.Grid(1)
		if err != nil {
			return "", err
		}
		focus, _ := g.TodayTotals()
		return report.IdleLabel(a.Cfg, focus), nil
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
	// A timer that fired during or just after a suspend must not advance a
	// block that was asleep.
	if _, err := a.Reconcile(); err != nil {
		return err
	}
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

	a.notifyTarget(b)
	return nil
}
