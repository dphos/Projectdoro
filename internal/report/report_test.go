package report_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"projectdoro/internal/config"
	"projectdoro/internal/report"
	"projectdoro/internal/store"
)

func day(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 12, 0, 0, 0, time.UTC)
}

func TestBuildAggregatesByProjectAndDay(t *testing.T) {
	today := day(2026, 12, 8)
	entries := []report.Entry{
		{Project: "api", Day: today, Duration: 90 * time.Minute},
		{Project: "api", Day: today.AddDate(0, 0, -2), Duration: 30 * time.Minute},
		{Project: "web", Day: today, Duration: 45 * time.Minute},
		{Break: true, Day: today, Duration: 10 * time.Minute},
		{Project: "old", Archived: true, Day: today.AddDate(0, 0, -20), Duration: time.Hour}, // outside window
	}

	g := report.Build(entries, 3, today)

	if got, want := len(g.Days), 3; got != want {
		t.Fatalf("days = %d, want %d", got, want)
	}
	if got, want := len(g.Rows), 2; got != want {
		t.Fatalf("rows = %d, want %d (archived entry outside window is ignored)", got, want)
	}
	// Ordered by total: api 2h, web 45m.
	if g.Rows[0].Name != "api" || g.Rows[0].Total != 2*time.Hour {
		t.Fatalf("first row = %+v, want api 2h", g.Rows[0])
	}
	if got, want := g.Rows[0].Cells[2], 90*time.Minute; got != want {
		t.Errorf("api today = %v, want %v", got, want)
	}
	if got, want := g.BreakTotal, 10*time.Minute; got != want {
		t.Errorf("break total = %v, want %v", got, want)
	}
	if got, want := g.GrandTotal, 2*time.Hour+45*time.Minute; got != want {
		t.Errorf("grand total = %v, want %v (breaks excluded)", got, want)
	}
}

func TestRenderAlignsColumns(t *testing.T) {
	today := day(2026, 12, 8)
	g := report.Build([]report.Entry{
		{Project: "api", Day: today, Duration: 90 * time.Minute},
		{Project: "projectdoro", Day: today, Duration: 7 * time.Minute},
	}, 2, today)

	out := report.Render(g)
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d lines:\n%s", len(lines), out)
	}
	if !strings.HasPrefix(lines[0], "project") {
		t.Errorf("header = %q", lines[0])
	}
	if !strings.Contains(lines[1], "1:30") {
		t.Errorf("api row = %q", lines[1])
	}
	if !strings.HasSuffix(lines[1], "1:30") {
		t.Errorf("total column = %q", lines[1])
	}
	if !strings.Contains(lines[2], "0:07") {
		t.Errorf("projectdoro row = %q", lines[2])
	}
}

func TestRenderArchivedAndEmpty(t *testing.T) {
	today := day(2026, 12, 8)
	g := report.Build([]report.Entry{{Project: "api", Archived: true, Day: today, Duration: time.Minute}}, 1, today)
	if !strings.Contains(report.Render(g), "api (archived)") {
		t.Errorf("archived project not labelled:\n%s", report.Render(g))
	}

	empty := report.Build(nil, 1, today)
	if !strings.Contains(report.Render(empty), "nothing measured") {
		t.Errorf("empty grid:\n%s", report.Render(empty))
	}
}

func TestHMAndClockFormatting(t *testing.T) {
	cases := []struct {
		d    time.Duration
		hm   string
		clk  string
		name string
	}{
		{90 * time.Minute, "1:30", "1:30:00", "over an hour"},
		{5 * time.Minute, "0:05", "05:00", "under an hour"},
		{0, ".", "00:00", "zero"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := report.HM(c.d); got != c.hm {
				t.Errorf("HM = %q, want %q", got, c.hm)
			}
			if got := report.Clock(c.d); got != c.clk {
				t.Errorf("Clock = %q, want %q", got, c.clk)
			}
		})
	}
}

func TestLabelStates(t *testing.T) {
	cfg := config.Default()
	min := int64(time.Minute / time.Millisecond)

	cases := []struct {
		name string
		b    *store.Block
		el   time.Duration
		want string
	}{
		{"idle", nil, 0, "\uf017"},
		{"running", &store.Block{Kind: store.KindFocus, Status: store.StatusRunning, TargetMs: 25 * min, ProjectName: "api"}, 12*time.Minute + 34*time.Second, "\uf04b 12:34/25:00 api"},
		{"paused", &store.Block{Kind: store.KindFocus, Status: store.StatusPaused, TargetMs: 25 * min, ProjectName: "api"}, 12 * time.Minute, "\uf04c 12:00/25:00 api"},
		{"overtime", &store.Block{Kind: store.KindFocus, Status: store.StatusRunning, TargetMs: 25 * min, ProjectName: "api"}, 32 * time.Minute, "\uf253 32:00/25:00 api"},
		{"break", &store.Block{Kind: store.KindBreak, Status: store.StatusRunning, TargetMs: 5 * min}, 3 * time.Minute, "\uf0f4 03:00/05:00"},
		{"no target", &store.Block{Kind: store.KindFocus, Status: store.StatusRunning, ProjectName: "api"}, 12 * time.Minute, "\uf04b 12:00 api"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := report.Label(cfg, c.b, c.el, nil); got != c.want {
				t.Errorf("Label = %q, want %q", got, c.want)
			}
		})
	}

	if got := report.Label(cfg, &store.Block{Kind: store.KindFocus, Status: store.StatusRunning, ProjectName: "api"}, 0, errors.New("unmeasurable")); !strings.Contains(got, "??:??") {
		t.Errorf("unmeasurable label = %q, want a placeholder", got)
	}
}
