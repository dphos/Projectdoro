// Package tui draws the grid. v1 is a viewer: Polybar is the control surface.
package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"projectdoro/internal/app"
	"projectdoro/internal/report"
)

type tickMsg time.Time

var (
	headerStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			Padding(0, 1).
			Bold(true)
	metaStyle   = lipgloss.NewStyle().Faint(true)
	footerStyle = lipgloss.NewStyle().Faint(true).MarginTop(1)
	errStyle    = lipgloss.NewStyle().Bold(true)
)

// Model is the TUI state.
type Model struct {
	app    *app.App
	days   int
	offset int // days scrolled back from today
	grid   report.Grid
	label  string
	err    error
}

// New builds the initial model.
func New(a *app.App, days int) Model {
	m := Model{app: a, days: days}
	m.reload()
	return m
}

// Init starts the refresh loop.
func (m Model) Init() tea.Cmd {
	return tea.Batch(tick(), m.refresh)
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m Model) refresh() tea.Msg {
	if _, err := m.app.Reconcile(); err != nil {
		return err
	}
	g, err := m.app.GridEnding(m.days, m.app.Clock.Now().AddDate(0, 0, -m.offset))
	if err != nil {
		return err
	}
	label, err := m.app.Describe()
	if err != nil {
		return err
	}
	return refreshedMsg{grid: g, label: label}
}

type refreshedMsg struct {
	grid  report.Grid
	label string
}

func (m *Model) reload() {
	if _, err := m.app.Reconcile(); err != nil {
		m.err = err
		return
	}
	if g, err := m.app.GridEnding(m.days, m.app.Clock.Now().AddDate(0, 0, -m.offset)); err == nil {
		m.grid = g
	} else {
		m.err = err
	}
	if label, err := m.app.Describe(); err == nil {
		m.label = label
	} else {
		m.err = err
	}
}

// Update handles keys, resizes and ticks.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "esc", "ctrl+c":
			return m, tea.Quit
		case "left", "h":
			m.offset++
		case "right", "l":
			if m.offset > 0 {
				m.offset--
			}
		case "r":
			m.err = nil
			return m, m.refresh
		}
	case tea.WindowSizeMsg:
		// The table is redrawn from the store; the terminal size only bounds
		// what we can show, so nothing to store beyond this.
		_ = msg
	case refreshedMsg:
		m.grid = msg.grid
		m.label = msg.label
		m.err = nil
	case tickMsg:
		return m, tea.Batch(tick(), m.refresh)
	}
	return m, nil
}

// View renders the screen.
func (m Model) View() string {
	if m.err != nil {
		return errStyle.Render("error: "+m.err.Error()) + "\n" + footerStyle.Render("q quit · r retry")
	}

	header := m.label
	if g := m.grid; len(g.Days) > 0 {
		focus, brk := g.TodayTotals()
		header = fmt.Sprintf("%s    today %s · break %s", m.label, hmOrZero(focus), hmOrZero(brk))
	}

	var b strings.Builder
	b.WriteString(headerStyle.Render(header))
	b.WriteString("\n")
	if len(m.grid.Days) > 0 {
		b.WriteString(metaStyle.Render(fmt.Sprintf("%s → %s", m.grid.Days[0].Format("2006-01-02"), m.grid.Days[len(m.grid.Days)-1].Format("2006-01-02"))))
		b.WriteString("\n\n")
	}
	b.WriteString(report.Render(m.grid))
	b.WriteString(footerStyle.Render("←/→ window · r refresh · q quit"))
	return b.String()
}

func hmOrZero(d time.Duration) string {
	if d < time.Minute {
		return "0:00"
	}
	return report.HM(d)
}
