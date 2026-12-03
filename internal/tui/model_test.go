package tui_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/qixuan/atc/internal/config"
	"github.com/qixuan/atc/internal/state"
	"github.com/qixuan/atc/internal/tui"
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

	m := tui.New(cfg, cfgPath, store)
	defer m.Close()
	// Short viewport triggers vertical column overflow.
	um, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 18})
	m = um.(tui.Model)

	vBefore := m.View()
	if !strings.Contains(vBefore, "↓ +") {
		t.Fatalf("expected vertical overflow indicator '↓ +' in compact viewport:\n%s", vBefore)
	}

	// Tab switches sectors and triggers horizontal sliding window for 5th sector.
	for i := 0; i < 4; i++ {
		um, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
		m = um.(tui.Model)
	}
	vFifth := m.View()
	if !strings.Contains(vFifth, "▸ eps") || !strings.Contains(vFifth, "‹ ") {
		t.Fatalf("expected horizontal sliding window on 5th sector 'eps':\n%s", vFifth)
	}

	// Move back to alpha and inspect quiet ready before sweep opens.
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab}) // wraps to alpha
	m = um.(tui.Model)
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
	for _, want := range []string{"✓ agy · ready", "? claude · permission", "× agy · network", "1 err", "1 perm", "1 confirm", "1 ready"} {
		if !strings.Contains(vAfter, want) {
			t.Fatalf("expected %q in rendered view:\n%s", want, vAfter)
		}
	}

	// Detaching from unread `ready` session marks it read -> transitions to `idle`.
	um, _ = m.Update(tui.AttachDoneMsg{SessionID: "3"})
	m = um.(tui.Model)
	s3, _ := store.Load("3")
	if s3.RawState != state.StateIdle {
		t.Fatalf("expected session 3 to become idle after attachDone, got %q", s3.RawState)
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
		DetachKey:    `C-\`,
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

	view1 := m.View()
	if !strings.Contains(view1, "█ ▸ ✻ task-one") {
		t.Fatalf("expected claude task-one focused initially:\n%s", view1)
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
}
