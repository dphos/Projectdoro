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
	cancelled []string
}

// lastFor returns the duration scheduled for a block, matching the unique unit
// name by its block-id prefix.
func (f *fakeScheduler) lastFor(blockID string) (time.Duration, bool) {
	var d time.Duration
	found := false
	for unit, after := range f.scheduled {
		if strings.HasPrefix(unit, "projectdoro-"+blockID) {
			d, found = after, true
		}
	}
	return d, found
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
