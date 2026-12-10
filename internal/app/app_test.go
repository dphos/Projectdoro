package app_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"projectdoro/internal/app"
	"projectdoro/internal/clock"
	"projectdoro/internal/config"
	"projectdoro/internal/store"
)

type fakeScheduler struct {
	scheduled map[string]time.Duration
	order     []string // units in the order they were scheduled
	cancelled []string
}

// lastFor returns the duration most recently scheduled for a block, matching
// the unique unit name by its block-id prefix. Order matters: a resume
// reschedules a block that was already scheduled at start.
func (f *fakeScheduler) lastFor(blockID string) (time.Duration, bool) {
	for i := len(f.order) - 1; i >= 0; i-- {
		if strings.HasPrefix(f.order[i], "projectdoro-"+blockID) {
			return f.scheduled[f.order[i]], true
		}
	}
	return 0, false
}

func (f *fakeScheduler) cancelledFor(blockID string) int {
	n := 0
	for _, unit := range f.cancelled {
		if strings.HasPrefix(unit, "projectdoro-"+blockID) {
			n++
		}
	}
	return n
}

func (f *fakeScheduler) Schedule(unit string, after time.Duration, _ string) error {
	if f.scheduled == nil {
		f.scheduled = map[string]time.Duration{}
	}
	f.scheduled[unit] = after
	f.order = append(f.order, unit)
	return nil
}

func (f *fakeScheduler) Cancel(unit string) error {
	f.cancelled = append(f.cancelled, unit)
	return nil
}

type fakeNotifier struct{ sent []string }

func (f *fakeNotifier) Send(title, body string) error {
	f.sent = append(f.sent, title+" / "+body)
	return nil
}

func newApp(t *testing.T) (*app.App, *clock.Fake, *fakeScheduler, *fakeNotifier) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	clk := clock.NewFake(time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC))
	sched := &fakeScheduler{}
	notifier := &fakeNotifier{}
	return &app.App{
		Store: st, Clock: clk, Sched: sched, Notifier: notifier, Cfg: config.Default(),
	}, clk, sched, notifier
}

func TestStartSchedulesTargetAndNotifies(t *testing.T) {
	a, _, sched, notifier := newApp(t)
	b, err := a.Start("api", -1)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if got, ok := sched.lastFor(b.ID); !ok || got != 25*time.Minute {
		t.Errorf("scheduled = %v (found=%t), want 25m", got, ok)
	}
	if len(notifier.sent) != 1 || notifier.sent[0] != "Focus block started / api · 25m" {
		t.Errorf("notifications = %v", notifier.sent)
	}
}

func TestPauseCancelsAndResumeReArmsWithRemaining(t *testing.T) {
	a, clk, sched, _ := newApp(t)
	b, err := a.Start("api", -1)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	clk.Advance(10 * time.Minute)

	if _, err := a.Pause(); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if got := sched.cancelledFor(b.ID); got != 1 {
		t.Fatalf("cancelled %d units for the block, want 1: %v", got, sched.cancelled)
	}

	if _, err := a.Resume(); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got, ok := sched.lastFor(b.ID); !ok || got != 15*time.Minute {
		t.Errorf("rescheduled = %v (found=%t), want 15m", got, ok)
	}
}

func TestFireTargetEarlyReschedulesWithoutNotifying(t *testing.T) {
	a, clk, sched, notifier := newApp(t)
	b, err := a.Start("api", -1)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	notifier.sent = nil
	clk.Advance(10 * time.Minute)

	if err := a.FireTarget(b.ID); err != nil {
		t.Fatalf("fire: %v", err)
	}
	if len(notifier.sent) != 0 {
		t.Errorf("notified early: %v", notifier.sent)
	}
	if got, ok := sched.lastFor(b.ID); !ok || got != 15*time.Minute {
		t.Errorf("rescheduled = %v (found=%t), want 15m", got, ok)
	}
}

func TestFireTargetNotifiesOnce(t *testing.T) {
	a, clk, _, notifier := newApp(t)
	b, err := a.Start("api", -1)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	notifier.sent = nil
	clk.Advance(25 * time.Minute)

	for i := 0; i < 3; i++ {
		if err := a.FireTarget(b.ID); err != nil {
			t.Fatalf("fire %d: %v", i, err)
		}
	}
	if len(notifier.sent) != 1 || notifier.sent[0] != "Focus block complete / api · 25m" {
		t.Errorf("notifications = %v, want exactly one completion", notifier.sent)
	}
}

func TestFireTargetIgnoresPausedBlock(t *testing.T) {
	a, clk, _, notifier := newApp(t)
	b, err := a.Start("api", -1)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := a.Pause(); err != nil {
		t.Fatalf("pause: %v", err)
	}
	notifier.sent = nil
	clk.Advance(time.Hour)

	if err := a.FireTarget(b.ID); err != nil {
		t.Fatalf("fire: %v", err)
	}
	if len(notifier.sent) != 0 {
		t.Errorf("paused block notified: %v", notifier.sent)
	}
}

func TestReconcilePausesAfterSuspend(t *testing.T) {
	a, clk, sched, notifier := newApp(t)
	b, err := a.Start("api", -1)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	notifier.sent = nil

	clk.Advance(10 * time.Minute)
	clk.Suspend(2 * time.Hour) // lid closed
	clk.Advance(time.Second)   // first poll after resume

	got, err := a.Reconcile()
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if got == nil || got.Status != store.StatusPaused {
		t.Fatalf("status = %+v, want paused", got)
	}
	if n := sched.cancelledFor(b.ID); n != 1 {
		t.Errorf("cancelled %d timers, want 1: %v", n, sched.cancelled)
	}
	if len(notifier.sent) != 1 || !strings.HasPrefix(notifier.sent[0], "Paused during suspend") {
		t.Errorf("notifications = %v, want one suspend notice", notifier.sent)
	}

	// The sleep is not work: only the awake minute plus the poll second count.
	elapsed, err := a.Elapsed(got)
	if err != nil {
		t.Fatalf("elapsed: %v", err)
	}
	if elapsed != 10*time.Minute+time.Second {
		t.Errorf("elapsed = %v, want 10m1s", elapsed)
	}

	// Idempotent, and the paused block ignores its late target.
	if again, err := a.Reconcile(); err != nil || again.Status != store.StatusPaused {
		t.Fatalf("second reconcile = %+v, %v", again, err)
	}
	if len(notifier.sent) != 1 {
		t.Errorf("reconcile notified twice: %v", notifier.sent)
	}
	if err := a.FireTarget(b.ID); err != nil {
		t.Fatalf("fire: %v", err)
	}
	if len(notifier.sent) != 1 {
		t.Errorf("paused block notified: %v", notifier.sent)
	}
}

func TestReconcileIgnoresOrdinaryRunning(t *testing.T) {
	a, clk, _, _ := newApp(t)
	if _, err := a.Start("api", -1); err != nil {
		t.Fatalf("start: %v", err)
	}
	clk.Advance(10 * time.Minute)

	got, err := a.Reconcile()
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if got == nil || got.Status != store.StatusRunning {
		t.Fatalf("status = %+v, want running", got)
	}
}

func TestReconcileAdvancesFocusIntoBreak(t *testing.T) {
	a, clk, sched, notifier := newApp(t)
	b, err := a.Start("api", 1)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	notifier.sent = nil

	clk.Advance(90 * time.Second) // the target passed 30s ago
	got, err := a.Reconcile()
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if got == nil || got.Kind != store.KindBreak || got.TargetMs != (5*time.Minute).Milliseconds() {
		t.Fatalf("next = %+v, want a 5m break", got)
	}
	if want := b.StartedAt.Add(time.Minute); !got.StartedAt.Equal(want) {
		t.Errorf("break started at %v, want %v", got.StartedAt, want)
	}
	if end, err := a.Elapsed(mustBlock(t, a, b.ID)); err != nil || end != time.Minute {
		t.Errorf("focus duration = %v, %v; want exactly 1m", end, err)
	}
	if len(notifier.sent) != 1 || notifier.sent[0] != "Focus block complete / api · 1m" {
		t.Errorf("notifications = %v", notifier.sent)
	}
	if d, ok := sched.lastFor(got.ID); !ok || d != 5*time.Minute {
		t.Errorf("break timer = %v (%t), want 5m", d, ok)
	}
}

func TestReconcileAdvancesBreakBackIntoFocus(t *testing.T) {
	a, clk, _, notifier := newApp(t)
	if _, err := a.Start("api", 1); err != nil {
		t.Fatalf("start: %v", err)
	}
	clk.Advance(90 * time.Second)
	brk, err := a.Reconcile()
	if err != nil || brk == nil || brk.Kind != store.KindBreak {
		t.Fatalf("first reconcile = %+v, %v", brk, err)
	}

	notifier.sent = nil
	clk.Advance(5 * time.Minute)
	got, err := a.Reconcile()
	if err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	if got == nil || got.Kind != store.KindFocus || got.ProjectName != "api" {
		t.Fatalf("next = %+v, want a focus on api", got)
	}
	if end, err := a.Elapsed(mustBlock(t, a, brk.ID)); err != nil || end != 5*time.Minute {
		t.Errorf("break duration = %v, %v; want exactly 5m", end, err)
	}
	if len(notifier.sent) != 1 || notifier.sent[0] != "Break over / 5m" {
		t.Errorf("notifications = %v", notifier.sent)
	}
}

func TestAutoAdvanceOffKeepsOvertime(t *testing.T) {
	a, clk, _, _ := newApp(t)
	a.Cfg.AutoAdvance = false
	b, err := a.Start("api", 1)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	clk.Advance(90 * time.Second)

	got, err := a.Reconcile()
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if got == nil || got.ID != b.ID || got.Status != store.StatusRunning {
		t.Fatalf("block = %+v, want it still running in overtime", got)
	}
}

func TestManualBreakFromIdleStopsTheCycle(t *testing.T) {
	a, clk, _, _ := newApp(t)
	if _, err := a.StartBreak(-1); err != nil {
		t.Fatalf("break: %v", err)
	}
	clk.Advance(6 * time.Minute)

	got, err := a.Reconcile()
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if got != nil {
		t.Fatalf("next = %+v, want idle after a break with no project", got)
	}
	if active, _ := a.Active(); active != nil {
		t.Fatalf("active = %+v, want none", active)
	}
}

func mustBlock(t *testing.T, a *app.App, id string) *store.Block {
	t.Helper()
	b, err := a.Store.Block(id)
	if err != nil {
		t.Fatalf("block %s: %v", id, err)
	}
	return b
}

func TestRecoverClosesOrphanAtLastSeen(t *testing.T) {
	a, clk, sched, notifier := newApp(t)
	b, err := a.Start("api", -1)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	notifier.sent = nil

	clk.Advance(10 * time.Minute)
	if _, err := a.Reconcile(); err != nil { // records last_seen at 10m
		t.Fatalf("reconcile: %v", err)
	}

	clk.Reboot("boot-2")
	clk.Advance(time.Hour) // the machine was off for an hour

	recovered, err := a.Recover()
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if recovered == nil || recovered.ID != b.ID {
		t.Fatalf("recovered = %+v, want block %s", recovered, b.ID)
	}
	if active, _ := a.Active(); active != nil {
		t.Fatalf("active = %+v, want none after recovery", active)
	}
	if d, err := a.Elapsed(mustBlock(t, a, b.ID)); err != nil || d != 10*time.Minute {
		t.Errorf("recovered duration = %v, %v; want 10m", d, err)
	}
	if len(notifier.sent) != 1 || notifier.sent[0] != "Recovered after reboot / api · 10m" {
		t.Errorf("notifications = %v", notifier.sent)
	}
	if n := sched.cancelledFor(b.ID); n != 1 {
		t.Errorf("cancelled %d timers, want 1", n)
	}
}

func TestReconcileRecoversBeforeHeartbeat(t *testing.T) {
	a, clk, _, _ := newApp(t)
	b, err := a.Start("api", -1)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	clk.Advance(10 * time.Minute)
	if _, err := a.Reconcile(); err != nil { // last_seen at 10m
		t.Fatalf("reconcile: %v", err)
	}

	clk.Reboot("boot-2")
	clk.Advance(3 * time.Hour)

	if got, err := a.Reconcile(); err != nil || got != nil {
		t.Fatalf("reconcile = %+v, %v; want idle after recovery", got, err)
	}
	// The heartbeat in Reconcile must not have moved last_seen to "now"; the
	// three hours the machine was off are not work.
	if d, err := a.Elapsed(mustBlock(t, a, b.ID)); err != nil || d != 10*time.Minute {
		t.Errorf("duration = %v, %v; want 10m", d, err)
	}
}

func TestRecoverLeavesSameBootAlone(t *testing.T) {
	a, clk, _, _ := newApp(t)
	b, err := a.Start("api", -1)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	clk.Advance(5 * time.Minute)

	got, err := a.Recover()
	if err != nil || got != nil {
		t.Fatalf("recover = %+v, %v; want no-op on the same boot", got, err)
	}
	if active, _ := a.Active(); active == nil || active.ID != b.ID {
		t.Fatal("a running block on the same boot must survive")
	}
}

func TestBreakRefusedWhileFocusRuns(t *testing.T) {
	a, _, _, _ := newApp(t)
	if _, err := a.Start("api", -1); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := a.StartBreak(-1); err == nil {
		t.Fatal("break should be refused while a focus block is active")
	}
}

func TestDiscardFreesTheSlot(t *testing.T) {
	a, _, _, _ := newApp(t)
	if _, err := a.Start("api", -1); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := a.Discard(); err != nil {
		t.Fatalf("discard: %v", err)
	}
	if _, err := a.Start("web", -1); err != nil {
		t.Fatalf("start after discard: %v", err)
	}
}

func TestGridEndingScrollsTheWindow(t *testing.T) {
	a, clk, _, _ := newApp(t)
	if _, err := a.Start("api", -1); err != nil {
		t.Fatalf("start: %v", err)
	}
	clk.Advance(20 * time.Minute)
	if _, err := a.End(nil); err != nil {
		t.Fatalf("end: %v", err)
	}

	today := clk.Now()
	g, err := a.GridEnding(3, today)
	if err != nil {
		t.Fatalf("grid: %v", err)
	}
	focus, _ := g.TodayTotals()
	if focus != 20*time.Minute {
		t.Errorf("today = %v, want 20m", focus)
	}

	// Scrolling one day back shows an empty window.
	old, err := a.GridEnding(3, today.AddDate(0, 0, -1))
	if err != nil {
		t.Fatalf("grid: %v", err)
	}
	if f, _ := old.TodayTotals(); f != 0 {
		t.Errorf("yesterday's today total = %v, want 0", f)
	}
}

func TestTargetZeroDisablesNotifications(t *testing.T) {
	a, _, sched, notifier := newApp(t)
	if _, err := a.Start("api", 0); err != nil {
		t.Fatalf("start: %v", err)
	}
	if len(sched.scheduled) != 0 {
		t.Errorf("scheduled = %v, want none", sched.scheduled)
	}
	// The start confirmation still fires, but without an invented duration.
	if len(notifier.sent) != 1 || notifier.sent[0] != "Focus block started / api" {
		t.Errorf("notifications = %v", notifier.sent)
	}
}
