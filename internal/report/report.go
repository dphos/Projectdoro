// Package report turns measured durations into the grid and the labels the
// Polybar module and the TUI display.
package report

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mattn/go-runewidth"

	"projectdoro/internal/config"
	"projectdoro/internal/store"
)

// Entry is one block's contribution to the grid.
type Entry struct {
	Project  string
	Archived bool
	Break    bool
	Day      time.Time // local calendar date, midnight
	Duration time.Duration
}

// Row is a project's line in the grid.
type Row struct {
	Name     string
	Archived bool
	Cells    []time.Duration
	Total    time.Duration
}

// Grid is the finished table.
type Grid struct {
	Days       []time.Time // oldest first
	Rows       []Row
	BreakCells []time.Duration
	BreakTotal time.Duration
	GrandTotal time.Duration
}

// Build aggregates entries into a grid of the last days local dates ending at
// today. Entries outside the window are ignored.
func Build(entries []Entry, days int, today time.Time) Grid {
	if days < 1 {
		days = 1
	}
	today = dateOf(today)
	g := Grid{Days: make([]time.Time, days)}
	for i := 0; i < days; i++ {
		g.Days[i] = today.AddDate(0, 0, -(days - 1 - i))
	}
	index := make(map[time.Time]int, days)
	for i, d := range g.Days {
		index[d] = i
	}

	type row struct {
		archived bool
		cells    []time.Duration
	}
	rows := map[string]*row{}
	order := []string{}

	for _, e := range entries {
		day := dateOf(e.Day)
		i, ok := index[day]
		if !ok {
			continue
		}
		if e.Break {
			if g.BreakCells == nil {
				g.BreakCells = make([]time.Duration, days)
			}
			g.BreakCells[i] += e.Duration
			g.BreakTotal += e.Duration
			continue
		}
		if e.Project == "" {
			continue
		}
		r, seen := rows[e.Project]
		if !seen {
			r = &row{cells: make([]time.Duration, days)}
			rows[e.Project] = r
			order = append(order, e.Project)
		}
		r.archived = r.archived || e.Archived
		r.cells[i] += e.Duration
		g.GrandTotal += e.Duration
	}

	for _, name := range order {
		r := rows[name]
		var total time.Duration
		for _, c := range r.cells {
			total += c
		}
		g.Rows = append(g.Rows, Row{Name: name, Archived: r.archived, Cells: r.cells, Total: total})
	}
	sort.SliceStable(g.Rows, func(i, j int) bool {
		if g.Rows[i].Total != g.Rows[j].Total {
			return g.Rows[i].Total > g.Rows[j].Total
		}
		return strings.ToLower(g.Rows[i].Name) < strings.ToLower(g.Rows[j].Name)
	})
	return g
}

// TodayTotals sums the newest column: focus work and break time for the last
// day in the window.
func (g Grid) TodayTotals() (focus, brk time.Duration) {
	for _, r := range g.Rows {
		if n := len(r.Cells); n > 0 {
			focus += r.Cells[n-1]
		}
	}
	if n := len(g.BreakCells); n > 0 {
		brk = g.BreakCells[n-1]
	}
	return focus, brk
}

func dateOf(t time.Time) time.Time {
	y, m, d := t.Local().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Local().Location())
}

// HM formats a duration as hours:minutes for grid cells; anything under a
// minute is a dot so the grid stays readable.
func HM(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	if m <= 0 {
		return "."
	}
	return fmt.Sprintf("%d:%02d", m/60, m%60)
}

// HMZero is HM for a total that must stay visible: a day with no work yet
// reads "0:00" instead of a dot.
func HMZero(d time.Duration) string {
	if d < time.Minute {
		return "0:00"
	}
	return HM(d)
}

// IdleLabel renders the label when no block is active. It always carries
// today's focus total so the module can never collapse to zero width.
func IdleLabel(cfg config.Config, today time.Duration) string {
	return cfg.Icons.Idle + " " + HMZero(today)
}

// Clock formats elapsed and target times as mm:ss, or h:mm:ss past an hour.
func Clock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int(d.Round(time.Second) / time.Second)
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

// Human formats a duration the way a notification body reads.
func Human(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	switch {
	case m < 60:
		return fmt.Sprintf("%dm", m)
	case m%60 == 0:
		return fmt.Sprintf("%dh", m/60)
	default:
		return fmt.Sprintf("%dh%dm", m/60, m%60)
	}
}

// Render draws the plain-text grid used by "pd report" and the TUI.
func Render(g Grid) string {
	nameWidth := len("project")
	names := make([]string, len(g.Rows))
	for i, r := range g.Rows {
		names[i] = displayName(r)
		if len(names[i]) > nameWidth {
			nameWidth = len(names[i])
		}
	}
	if len("break") > nameWidth {
		nameWidth = len("break")
	}

	var b strings.Builder
	b.WriteString(pad("project", nameWidth))
	for _, d := range g.Days {
		b.WriteString(" ")
		b.WriteString(padLeft(fmt.Sprintf("%02d", d.Day()), 5))
	}
	b.WriteString(" ")
	b.WriteString(padLeft("total", 6))
	b.WriteString("\n")

	writeCells := func(cells []time.Duration, total time.Duration) {
		for _, c := range cells {
			b.WriteString(" ")
			b.WriteString(padLeft(HM(c), 5))
		}
		b.WriteString(" ")
		b.WriteString(padLeft(HM(total), 6))
		b.WriteString("\n")
	}

	for i, r := range g.Rows {
		b.WriteString(pad(names[i], nameWidth))
		writeCells(r.Cells, r.Total)
	}
	if g.BreakCells != nil {
		b.WriteString(pad("break", nameWidth))
		writeCells(g.BreakCells, g.BreakTotal)
	}
	if len(g.Rows) == 0 && g.BreakCells == nil {
		b.WriteString(pad("—", nameWidth) + " nothing measured in this window\n")
	}
	return b.String()
}

func displayName(r Row) string {
	if r.Archived {
		return r.Name + " (archived)"
	}
	return r.Name
}

func pad(s string, w int) string {
	width := runewidth.StringWidth(s)
	if width >= w {
		return s
	}
	return s + strings.Repeat(" ", w-width)
}

func padLeft(s string, w int) string {
	width := runewidth.StringWidth(s)
	if width >= w {
		return s
	}
	return strings.Repeat(" ", w-width) + s
}

// Label is the single Polybar line.
func Label(cfg config.Config, b *store.Block, elapsed time.Duration, elapsedErr error) string {
	if b == nil {
		return cfg.Icons.Idle
	}

	var icon string
	switch {
	case b.Status == store.StatusPaused:
		icon = cfg.Icons.Paused
	case b.IsBreak():
		icon = cfg.Icons.Break
	case b.TargetMs > 0 && elapsed > time.Duration(b.TargetMs)*time.Millisecond:
		icon = cfg.Icons.Overtime
	default:
		icon = cfg.Icons.Running
	}

	clock := "??:??"
	if elapsedErr == nil {
		clock = Clock(elapsed)
	}
	if b.TargetMs > 0 {
		clock += "/" + Clock(time.Duration(b.TargetMs)*time.Millisecond)
	}

	if b.IsBreak() {
		return icon + " " + clock
	}
	return icon + " " + clock + " " + b.ProjectName
}
