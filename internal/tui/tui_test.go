package tui

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"projectdoro/internal/app"
	"projectdoro/internal/clock"
	"projectdoro/internal/config"
	"projectdoro/internal/notify"
	"projectdoro/internal/store"
)

func testApp(t *testing.T) *app.App {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return &app.App{
		Store:    st,
		Clock:    clock.NewFake(time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)),
		Sched:    notify.NoopSchedule{},
		Notifier: notify.NoopNotifier{},
		Cfg:      config.Default(),
	}
}

func TestWindowScrollsBackButNotForward(t *testing.T) {
	m := New(testApp(t), 3)

	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRight})
	if got := next.(Model).offset; got != 0 {
		t.Errorf("offset after right at today = %d, want 0", got)
	}

	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	if got := next.(Model).offset; got != 1 {
		t.Errorf("offset after left = %d, want 1", got)
	}

	next, _ = next.(Model).Update(tea.KeyMsg{Type: tea.KeyRight})
	if got := next.(Model).offset; got != 0 {
		t.Errorf("offset after right = %d, want 0", got)
	}
}

func TestQuitKeyReturnsQuitCommand(t *testing.T) {
	m := New(testApp(t), 3)
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if cmd == nil {
		t.Fatal("q produced no command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Errorf("q produced %T, want tea.QuitMsg", cmd())
	}
}

func TestViewShowsRunningBlockAndGrid(t *testing.T) {
	a := testApp(t)
	if _, err := a.Start("api", -1); err != nil {
		t.Fatalf("start: %v", err)
	}
	m := New(a, 3)
	m.reload()

	view := m.View()
	for _, want := range []string{"api", "today", "project", "q quit"} {
		if !strings.Contains(view, want) {
			t.Errorf("view missing %q:\n%s", want, view)
		}
	}
}
