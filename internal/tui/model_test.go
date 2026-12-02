package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/qixuan/atc/internal/config"
	"github.com/qixuan/atc/internal/state"
)

func TestNavigationOverflowAndAutoSweep(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := config.Config{
		SweepMinutes: 20,
		DetachKey:    `C-\`,
		DefaultAgent: "claude",
		Agents:       config.DefaultAgents(),
		Sectors: []config.Sector{
			{Name: "alpha", Path: "/tmp/a"},
			{Name: "beta", Path: "/tmp/b"},
			{Name: "gamma", Path: "/tmp/c"},
			{Name: "delta", Path: "/tmp/d"},
			{Name: "eps", Path: "/tmp/e"},
		},
	}

	base := time.Now()
	doneAt := base.Add(1 * time.Minute)
	// Seed 5 tasks in alpha (including 1 completed within sweep window, 1 ask, 1 perm)
	seed := []state.Session{
		{ID: "1", Sector: "alpha", Agent: "claude", Title: "t1", RawState: state.StateRun, CreatedAt: base},
		{ID: "2", Sector: "alpha", Agent: "codex", Title: "t2", RawState: state.StateAsk, Reason: "confirm", CreatedAt: base.Add(time.Second)},
		{ID: "3", Sector: "alpha", Agent: "agy", Title: "t3", RawState: state.StateOK, CompletedAt: &doneAt, CreatedAt: base.Add(2 * time.Second)},
		{ID: "4", Sector: "alpha", Agent: "claude", Title: "t4", RawState: state.StatePerm, Reason: "permission", CreatedAt: base.Add(3 * time.Second)},
		{ID: "5", Sector: "alpha", Agent: "agy", Title: "t5", RawState: state.StateErr, Reason: "network", CreatedAt: base.Add(4 * time.Second)},
	}
	for _, s := range seed {
		if err := store.Save(s); err != nil {
			t.Fatalf("Save: %v", err)
		}
	}

	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.toml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatalf("config.Save: %v", err)
	}

	m := New(cfg, cfgPath, store)
	defer m.cancel()
	// Short viewport to trigger vertical column overflow (visibleRowsPerCol = 2)
	um, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 18})
	m = um.(Model)

	vBefore := m.View()
	if !strings.Contains(vBefore, "↓ +") {
		t.Fatalf("expected vertical overflow indicator '↓ +' in compact viewport:\n%s", vBefore)
	}

	// Tab switches sectors and triggers horizontal sliding window for 5th sector.
	for i := 0; i < 4; i++ {
		um, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
		m = um.(Model)
	}
	if m.colIdx != 4 || m.colOffset == 0 {
		t.Fatalf("expected colIdx=4 and colOffset>0, got colIdx=%d colOffset=%d", m.colIdx, m.colOffset)
	}

	// Move back to alpha and advance time past nextSweepAt -> automatic sweep reveals ok!
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab}) // wraps to 0
	m = um.(Model)
	um, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 36}) // tall enough to show all 5
	m = um.(Model)
	um, _ = m.Update(tickMsg(m.nextSweepAt.Add(time.Second)))
	m = um.(Model)

	vAfter := m.View()
	for _, want := range []string{"✓ agy · ready", "? claude · permission", "× agy · network", "1 err", "1 perm", "1 confirm", "1 ready"} {
		if !strings.Contains(vAfter, want) {
			t.Fatalf("expected %q in rendered view:\n%s", want, vAfter)
		}
	}

	// Detaching from unread `ready` session marks it read -> transitions to `idle`!
	um, _ = m.Update(attachDoneMsg{sessionID: "3"})
	m = um.(Model)
	s3, _ := store.Load("3")
	if s3.RawState != state.StateIdle {
		t.Fatalf("expected session 3 to become idle after attachDone, got %q", s3.RawState)
	}

	// Test inline sector creation (N) and removal (X)
	newDir := filepath.Join(tmp, "new-proj")
	if err := os.MkdirAll(newDir, 0o755); err != nil {
		t.Fatal(err)
	}
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'N'}})
	m = um.(Model)
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(newDir)})
	m = um.(Model)
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = um.(Model)
	if len(m.cfg.Sectors) != 6 || m.cfg.Sectors[5].Name != "new-proj" {
		t.Fatalf("expected new-proj sector added, got %+v", m.cfg.Sectors)
	}

	// Remove newly created empty sector with X
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'X'}})
	m = um.(Model)
	if len(m.cfg.Sectors) != 5 {
		t.Fatalf("expected sector removed, got %d", len(m.cfg.Sectors))
	}
}

func TestFocusedTaskCardHighlight(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := config.Config{
		SweepMinutes: 20,
		DetachKey:    `C-\`,
		DefaultAgent: "claude",
		Agents:       config.DefaultAgents(),
		Sectors:      []config.Sector{{Name: "alpha", Path: "/tmp/a"}},
	}
	base := time.Now()
	sessions := []state.Session{
		{ID: "1", Sector: "alpha", Agent: "claude", Title: "task-one", RawState: state.StateRun, CreatedAt: base},
		{ID: "2", Sector: "alpha", Agent: "codex", Title: "task-two", RawState: state.StateAsk, Reason: "confirm", CreatedAt: base.Add(time.Second)},
	}
	for _, s := range sessions {
		if err := store.Save(s); err != nil {
			t.Fatalf("Save: %v", err)
		}
	}

	m := New(cfg, "", store)
	defer m.cancel()

	focusedCard := m.renderTask(sessions[0], 30, true)
	unfocusedCard := m.renderTask(sessions[0], 30, false)

	for _, want := range []string{"█", "▸", " > "} {
		if !strings.Contains(focusedCard, want) {
			t.Fatalf("expected focused card to contain %q, got:\n%s", want, focusedCard)
		}
	}
	if strings.Contains(unfocusedCard, "█") || strings.Contains(unfocusedCard, "▸") {
		t.Fatalf("expected unfocused card not to contain focus glyphs, got:\n%s", unfocusedCard)
	}
	for _, card := range []string{focusedCard, unfocusedCard} {
		for _, line := range strings.Split(card, "\n") {
			if got := lipgloss.Width(line); got != 30 {
				t.Fatalf("expected card line width 30, got %d for %q", got, line)
			}
		}
	}

	// Verify moving selection down shifts focus highlight to task-two
	um, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = um.(Model)
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	m = um.(Model)
	if m.rowIdx != 1 {
		t.Fatalf("expected rowIdx=1 after j, got %d", m.rowIdx)
	}
	view := m.View()
	if !strings.Contains(view, "█ ▸ ◈ task-two") {
		t.Fatalf("expected task-two focused with codex icon in view:\n%s", view)
	}
	if strings.Contains(view, "█ ▸ ✻ task-one") {
		t.Fatalf("expected task-one not focused in view:\n%s", view)
	}

	// Verify empty/legacy-"new" titles stay blank (never render "new") and each agent renders its own icon
	for _, tc := range []struct {
		agent string
		icon  string
		title string
	}{
		{"claude", "✻", ""},
		{"codex", "◈", "new"},
		{"agy", "✦", ""},
	} {
		s := state.Session{ID: tc.agent, Sector: "alpha", Agent: tc.agent, Title: tc.title, RawState: state.StateIdle}
		for _, focused := range []bool{false, true} {
			card := m.renderTask(s, 30, focused)
			if !strings.Contains(card, tc.icon) {
				t.Fatalf("expected %s card to contain icon %q, got:\n%s", tc.agent, tc.icon, card)
			}
			if strings.Contains(card, "new") {
				t.Fatalf("expected %s card with title %q not to render 'new', got:\n%s", tc.agent, tc.title, card)
			}
			for _, line := range strings.Split(card, "\n") {
				if got := lipgloss.Width(line); got != 30 {
					t.Fatalf("expected %s card line width 30, got %d for %q", tc.agent, got, line)
				}
			}
		}
	}

	// Verify TrueColor focus background ANSI sequence survives View() rendering
	prevProfile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(prevProfile)

	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	m = um.(Model)
	colorView := m.View()
	focusBgSample := lipgloss.NewStyle().Background(colFocusWorkBg).Render(" ")
	if !strings.Contains(colorView, focusBgSample) {
		t.Fatalf("expected focused working background %q in View()", focusBgSample)
	}
	if !strings.Contains(colorView, "⠋ claude") {
		t.Fatalf("expected working spinner '⠋ claude' in View()")
	}
}
