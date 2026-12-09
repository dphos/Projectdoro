package store_test

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"projectdoro/internal/clock"
	"projectdoro/internal/store"
)

func open(t *testing.T) (*store.Store, *clock.Fake) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st, clock.NewFake(time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC))
}

func elapsed(t *testing.T, st *store.Store, clk clock.Clock, blockID string) time.Duration {
	t.Helper()
	spans, err := st.Spans(blockID)
	if err != nil {
		t.Fatalf("spans: %v", err)
	}
	var total time.Duration
	for _, sp := range spans {
		d, err := sp.Duration(clk)
		if err != nil {
			return -1
		}
		total += d
	}
	return total
}

func TestBlockDurationExcludesPausedTime(t *testing.T) {
	st, clk := open(t)
	b, err := st.StartBlock(store.KindFocus, "api", (25 * time.Minute).Milliseconds(), clk)
	if err != nil {
		t.Fatalf("start: %v", err)
	}

	clk.Advance(10 * time.Minute)
	if err := st.Pause(b.ID, clk); err != nil {
		t.Fatalf("pause: %v", err)
	}

	clk.Advance(30 * time.Minute) // lunch, not work
	if err := st.Resume(b.ID, clk); err != nil {
		t.Fatalf("resume: %v", err)
	}
	clk.Advance(5 * time.Minute)

	if got, want := elapsed(t, st, clk, b.ID), 15*time.Minute; got != want {
		t.Errorf("duration = %v, want %v", got, want)
	}
}

func TestSuspendDoesNotCountAsWork(t *testing.T) {
	st, clk := open(t)
	b, err := st.StartBlock(store.KindFocus, "api", (25 * time.Minute).Milliseconds(), clk)
	if err != nil {
		t.Fatalf("start: %v", err)
	}

	clk.Advance(20 * time.Minute)
	clk.Suspend(16 * time.Hour) // lid closed overnight
	clk.Advance(5 * time.Minute)

	if got, want := elapsed(t, st, clk, b.ID), 25*time.Minute; got != want {
		t.Errorf("duration = %v, want %v (suspended time must not count)", got, want)
	}
}

func TestRebootedBlockMustBeClosedExplicitly(t *testing.T) {
	st, clk := open(t)
	b, err := st.StartBlock(store.KindFocus, "api", (25 * time.Minute).Milliseconds(), clk)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	clk.Advance(10 * time.Minute)

	clk.Reboot("boot-2")

	if err := st.End(b.ID, nil, clk); !errors.Is(err, store.ErrBootMismatch) {
		t.Fatalf("End without --at = %v, want ErrBootMismatch", err)
	}

	at := clk.Now() // user declares the real end
	if err := st.End(b.ID, &at, clk); err != nil {
		t.Fatalf("End with --at: %v", err)
	}
	if got, want := elapsed(t, st, clk, b.ID), 10*time.Minute; got != want {
		t.Errorf("declared duration = %v, want %v", got, want)
	}
}

func TestOnlyOneBlockAtATime(t *testing.T) {
	st, clk := open(t)
	if _, err := st.StartBlock(store.KindFocus, "api", 0, clk); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := st.StartBlock(store.KindFocus, "web", 0, clk); !errors.Is(err, store.ErrBlockActive) {
		t.Fatalf("second start = %v, want ErrBlockActive", err)
	}
	if _, err := st.StartBlock(store.KindBreak, "", 0, clk); !errors.Is(err, store.ErrBlockActive) {
		t.Fatalf("break while focus = %v, want ErrBlockActive", err)
	}
}

func TestArchivedProjectRefusesNewBlocks(t *testing.T) {
	st, clk := open(t)
	if _, err := st.StartBlock(store.KindFocus, "api", 0, clk); err != nil {
		t.Fatalf("start: %v", err)
	}
	b, _ := st.ActiveBlock()
	if err := st.End(b.ID, nil, clk); err != nil {
		t.Fatalf("end: %v", err)
	}
	if err := st.SetArchived("api", true); err != nil {
		t.Fatalf("archive: %v", err)
	}
	if _, err := st.StartBlock(store.KindFocus, "api", 0, clk); !errors.Is(err, store.ErrProjectArchived) {
		t.Fatalf("start archived = %v, want ErrProjectArchived", err)
	}
}

func TestRenameKeepsHistory(t *testing.T) {
	st, clk := open(t)
	b, err := st.StartBlock(store.KindFocus, "api", 0, clk)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := st.End(b.ID, nil, clk); err != nil {
		t.Fatalf("end: %v", err)
	}
	if err := st.RenameProject("api", "api-v2"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	blocks, err := st.BlocksSince(clk.Now().AddDate(0, 0, -1))
	if err != nil {
		t.Fatalf("blocks: %v", err)
	}
	if len(blocks) != 1 || blocks[0].ProjectName != "api-v2" {
		t.Fatalf("history = %+v, want the renamed project", blocks)
	}
}

func TestDiscardHidesBlockFromReports(t *testing.T) {
	st, clk := open(t)
	b, err := st.StartBlock(store.KindFocus, "api", 0, clk)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	clk.Advance(time.Minute)
	if err := st.Discard(b.ID); err != nil {
		t.Fatalf("discard: %v", err)
	}
	if active, _ := st.ActiveBlock(); active != nil {
		t.Fatalf("active = %+v, want none", active)
	}
	blocks, err := st.BlocksSince(clk.Now().AddDate(0, 0, -1))
	if err != nil {
		t.Fatalf("blocks: %v", err)
	}
	if len(blocks) != 0 {
		t.Fatalf("blocks = %v, want none", blocks)
	}
}

func TestBreaksAreNotAttributedToProjects(t *testing.T) {
	st, clk := open(t)
	b, err := st.StartBlock(store.KindBreak, "", (5 * time.Minute).Milliseconds(), clk)
	if err != nil {
		t.Fatalf("start break: %v", err)
	}
	clk.Advance(3 * time.Minute)
	if err := st.End(b.ID, nil, clk); err != nil {
		t.Fatalf("end: %v", err)
	}
	blocks, err := st.BlocksSince(clk.Now().AddDate(0, 0, -1))
	if err != nil {
		t.Fatalf("blocks: %v", err)
	}
	if len(blocks) != 1 || !blocks[0].IsBreak() || blocks[0].ProjectName != "" {
		t.Fatalf("blocks = %+v, want a single project-less break", blocks)
	}
}
