package tui_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/qixuan/atc/internal/config"
	"github.com/qixuan/atc/internal/state"
	"github.com/qixuan/atc/internal/tui"
)

func boardKey(m tui.Model, key string) (tui.Model, tea.Cmd) {
	msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
	switch key {
	case "enter":
		msg = tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	case "ctrl+c":
		msg = tea.KeyMsg{Type: tea.KeyCtrlC}
	case "tab":
		msg = tea.KeyMsg{Type: tea.KeyTab}
	case "shift+tab":
		msg = tea.KeyMsg{Type: tea.KeyShiftTab}
	case "left":
		msg = tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		msg = tea.KeyMsg{Type: tea.KeyRight}
	}
	updated, cmd := m.Update(msg)
	return updated.(tui.Model), cmd
}

func TestNavigationOverflowAndAutoSweep(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := config.Config{
		SweepMinutes: 20,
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

	m := tui.New(cfg, cfgPath, store)
	defer m.Close()
	// Short viewport triggers vertical column overflow.
	um, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 18})
	m = um.(tui.Model)

	vBefore := m.View()
	if !strings.Contains(vBefore, "↓ +") {
		t.Fatalf("expected vertical overflow indicator '↓ +' in compact viewport:\n%s", vBefore)
	}

	// All five workspaces are on the map. Vertical movement follows the visual column.
	for _, name := range []string{"alpha", "beta", "gamma", "delta", "eps"} {
		if !strings.Contains(vBefore, name) {
			t.Fatalf("workspace %q missing on initial map:\n%s", name, vBefore)
		}
	}
	m, _ = boardKey(m, "j")
	for _, key := range []string{"h", "l", "j"} {
		m, _ = boardKey(m, key) // edges of the incomplete last row
	}
	if v := m.View(); !strings.Contains(v, "▸ eps") || strings.Contains(v, "t1") {
		t.Fatalf("expected empty workspace eps below alpha:\n%s", v)
	}
	m, _ = boardKey(m, "k")
	m, _ = boardKey(m, "l")
	if v := m.View(); !strings.Contains(v, "▸ beta") {
		t.Fatalf("expected beta to the right of alpha:\n%s", v)
	}
	m, _ = boardKey(m, "h")
	m, _ = boardKey(m, "tab")
	for range 4 {
		m, _ = boardKey(m, "j")
	}
	if v := m.View(); !strings.Contains(v, "█ ▸ ✦ t5") || !strings.Contains(v, "↑ +") {
		t.Fatalf("last card must be visible after scrolling:\n%s", v)
	}
	um, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 36}) // tall enough to show all 5
	m = um.(tui.Model)

	vPreSweep := m.View()
	if !strings.Contains(vPreSweep, "✓ agy") || strings.Contains(vPreSweep, "✓ agy · ready") || strings.Contains(vPreSweep, "1 ready") {
		t.Fatalf("expected quiet ready ('✓ agy' without sweep highlight) before sweep:\n%s", vPreSweep)
	}

	// Advance time past the 20-minute sweep interval -> automatic sweep reveals ready batch.
	um, _ = m.Update(tui.TickMsg(base.Add(21 * time.Minute)))
	m = um.(tui.Model)

	vAfter := m.View()
	if strings.Contains(vAfter, "1 ready") || strings.Contains(vAfter, "1 err") {
		t.Fatalf("top bar still shows status counters:\n%s", vAfter)
	}
	for _, want := range []string{"⠙ ! ✓ ? ×", "✓ agy · ready", "? claude · permission", "× agy · network", "█ ▸ ✦ t5", "sweep 20:00"} {
		if !strings.Contains(vAfter, want) {
			t.Fatalf("expected %q in rendered view:\n%s", want, vAfter)
		}
	}

	// Detaching from unread `ready` session marks it read -> transitions to `idle`.
	um, _ = m.Update(tui.AttachDoneMsg{SessionID: "3"})
	m = um.(tui.Model)
	s3, _ := store.Load("3")
	if s3.RawState != state.StateReady || !s3.SeenAfterComplete || !strings.Contains(m.View(), "⠙ ! – ? ×") {
		t.Fatalf("expected session 3 to retain its reported completion and display as idle after inspection: %+v", s3)
	}

	// Test inline sector creation (N) and removal (X) via persisted config + rendered view.
	newDir := filepath.Join(tmp, "new-proj")
	if err := os.MkdirAll(newDir, 0o755); err != nil {
		t.Fatal(err)
	}
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'N'}})
	m = um.(tui.Model)
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(newDir)})
	m = um.(tui.Model)
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = um.(tui.Model)
	loadedCfg, err := config.LoadFrom(cfgPath)
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if len(loadedCfg.Sectors) != 6 || loadedCfg.Sectors[5].Name != "new-proj" || !strings.Contains(m.View(), "▸ new-proj") {
		t.Fatalf("expected new-proj sector added and focused, got sectors=%+v", loadedCfg.Sectors)
	}

	// Remove newly created empty sector with X.
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'X'}})
	m = um.(tui.Model)
	loadedCfg, err = config.LoadFrom(cfgPath)
	if err != nil {
		t.Fatalf("LoadFrom after remove: %v", err)
	}
	if len(loadedCfg.Sectors) != 5 {
		t.Fatalf("expected sector removed, got %d", len(loadedCfg.Sectors))
	}
}

func TestFocusedCardAndAgentIcons(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := config.Config{
		SweepMinutes: 20,
		DefaultAgent: "claude",
		Agents:       config.DefaultAgents(),
		Sectors:      []config.Sector{{Name: "alpha", Path: "/tmp/a"}},
	}
	base := time.Now()
	sessions := []state.Session{
		{ID: "1", Sector: "alpha", Agent: "claude", Title: "task-one", RawState: state.StateWorking, CreatedAt: base},
		{ID: "2", Sector: "alpha", Agent: "codex", Title: "", RawState: state.StateIdle, CreatedAt: base.Add(time.Second)},
		{ID: "3", Sector: "alpha", Agent: "agy", Title: "new", RawState: state.StateIdle, CreatedAt: base.Add(2 * time.Second)},
	}
	for _, s := range sessions {
		if err := store.Save(s); err != nil {
			t.Fatalf("Save: %v", err)
		}
	}

	m := tui.New(cfg, "", store)
	defer m.Close()
	um, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = um.(tui.Model)

	if view := m.View(); !strings.Contains(view, "▸ alpha") || strings.Contains(view, "█ ▸") {
		t.Fatalf("expected initial focus on map:\n%s", view)
	}
	for _, key := range []string{"enter", "x"} {
		var cmd tea.Cmd
		m, cmd = boardKey(m, key)
		if cmd != nil || strings.Contains(m.View(), "Close agent?") {
			t.Fatalf("map key %q acted on a card", key)
		}
	}
	m, _ = boardKey(m, "tab")
	view1 := m.View()
	if !strings.Contains(view1, "█ ▸ ✻ task-one") {
		t.Fatalf("expected claude task-one focused after Tab:\n%s", view1)
	}
	for _, want := range []string{"✻", "◈", "✦"} {
		if !strings.Contains(view1, want) {
			t.Fatalf("expected agent icon %q in view:\n%s", want, view1)
		}
	}
	if strings.Contains(view1, "✦ new") || strings.Contains(view1, "◈ new") {
		t.Fatalf("expected empty/legacy-'new' sessions not to display 'new' title:\n%s", view1)
	}

	// Pressing j moves focus highlight to the second card.
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	m = um.(tui.Model)
	view2 := m.View()
	if !strings.Contains(view2, "█ ▸ ◈") || strings.Contains(view2, "█ ▸ ✻ task-one") {
		t.Fatalf("expected focus highlight moved to codex card after j:\n%s", view2)
	}
	m, _ = boardKey(m, "shift+tab")
	if !strings.Contains(m.View(), "▸ alpha") || strings.Contains(m.View(), "█ ▸") {
		t.Fatal("Shift+Tab did not return focus to the map")
	}
	m, _ = boardKey(m, "tab")
	if !strings.Contains(m.View(), "█ ▸ ◈") {
		t.Fatal("toggling focus lost the selected card")
	}
}

func TestMapReflowsWithTerminalAndKeepsAgentOrder(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{}
	for _, name := range strings.Fields("atc api web docs infra mobile tools sandbox worker cli auth data") {
		cfg.Sectors = append(cfg.Sectors, config.Sector{Name: name})
	}
	base := time.Now()
	for i := range 8 {
		id := fmt.Sprintf("task-%d", i)
		if err := store.Save(state.Session{ID: id, Sector: "api", Agent: "codex", Title: id, RawState: state.StateAsk, CreatedAt: base.Add(time.Duration(i) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	m := tui.New(cfg, "", store)
	t.Cleanup(m.Close)
	resize := func(width, height int) {
		updated, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
		m = updated.(tui.Model)
	}
	resize(100, 28)
	m, _ = boardKey(m, "right")
	view := m.View()
	mapPart, _, ok := strings.Cut(view, "api  8 agents")
	if !ok || !strings.Contains(mapPart, "▸ api") || strings.Count(mapPart, "!") != 8 {
		t.Fatalf("expected all eight agent markers for api, including wrapped markers:\n%s", view)
	}
	for _, sector := range cfg.Sectors {
		if !strings.Contains(mapPart, sector.Name) {
			t.Fatalf("workspace %q missing on map:\n%s", sector.Name, view)
		}
	}
	m, _ = boardKey(m, "j")
	if !strings.Contains(m.View(), "▸ mobile") {
		t.Fatal("expected mobile directly below api in four-column map")
	}
	resize(52, 22)
	m, _ = boardKey(m, "k")
	if !strings.Contains(m.View(), "▸ docs") {
		t.Fatalf("expected docs directly above mobile after reflow to two columns:\n%s", m.View())
	}
	m, _ = boardKey(m, "k") // api
	m, _ = boardKey(m, "tab")
	for range 7 {
		m, _ = boardKey(m, "j")
	}
	for _, size := range [][2]int{{52, 22}, {34, 15}, {100, 44}} {
		resize(size[0], size[1])
		view = m.View()
		if lipgloss.Width(view) != size[0] || lipgloss.Height(view) != size[1] {
			t.Fatalf("view exceeded terminal %v", size)
		}
		if !strings.Contains(view, "█ ▸ ◈ task-7") {
			t.Fatalf("focused card was lost on resize to %v:\n%s", size, view)
		}
		for _, line := range strings.Split(view, "\n") {
			if strings.Contains(line, "█ ▸ ◈ task-7") && lipgloss.Width(strings.TrimRight(line, " ")) != size[0]-3 {
				t.Fatalf("card did not extend to the right margin:\n%s", line)
			}
		}
	}
}
