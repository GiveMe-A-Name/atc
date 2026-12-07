package tui_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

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
	case "up":
		msg = tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		msg = tea.KeyMsg{Type: tea.KeyDown}
	case `ctrl+\`:
		msg = tea.KeyMsg{Type: tea.KeyCtrlBackslash}
	case "ctrl+/", "ctrl+_":
		msg = tea.KeyMsg{Type: tea.KeyCtrlUnderscore}
	case "left":
		msg = tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		msg = tea.KeyMsg{Type: tea.KeyRight}
	}
	updated, cmd := m.Update(msg)
	return updated.(tui.Model), cmd
}

func TestNavigationOverflowAndSessionStatuses(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cfg := config.Config{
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
	seed := []state.Session{
		{ID: "1", Sector: "alpha", Agent: "claude", Title: "t1", RawState: state.StateWorking, CreatedAt: base},
		{ID: "2", Sector: "alpha", Agent: "codex", Title: "t2", RawState: state.StateAsk, Reason: "confirm", CreatedAt: base.Add(time.Second)},
		{ID: "3", Sector: "alpha", Agent: "agy", Title: "t3", RawState: state.StateReady, CreatedAt: base.Add(2 * time.Second)},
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

	// All workspaces stay visible while navigating their cards.
	for _, name := range []string{"alpha", "beta", "gamma", "delta", "eps"} {
		if !strings.Contains(vBefore, name) {
			t.Fatalf("workspace %q missing on initial map:\n%s", name, vBefore)
		}
	}
	for range 4 {
		m, _ = boardKey(m, "j")
	}
	if v := m.View(); !strings.Contains(v, "█ ▸ ✦ t5") || !strings.Contains(v, "↑ +") {
		t.Fatalf("last card must be visible after scrolling:\n%s", v)
	}
	um, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 36}) // tall enough to show all 5
	m = um.(tui.Model)

	// A normal animation tick advances the working marker only.
	um, _ = m.Update(tui.TickMsg{})
	m = um.(tui.Model)

	vAfter := m.View()
	if strings.Contains(vAfter, "1 ready") || strings.Contains(vAfter, "1 err") || strings.Contains(vAfter, "sweep") {
		t.Fatalf("top bar still shows status counters or a countdown:\n%s", vAfter)
	}
	for _, want := range []string{"⠙ ! ✓ ? ×", "▌   ✓ agy · ready", "│   ! codex · ask", "│   ? claude · permission", "█   × agy · network", "5 workspaces · 5 agents"} {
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

	// Test inline sector creation (N) and removal (D) via persisted config + rendered view.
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

	// Confirm removal of the newly created empty sector.
	m, _ = boardKey(m, "D")
	m, _ = boardKey(m, "y")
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
		DefaultAgent: "claude",
		Agents:       config.DefaultAgents(),
		Sectors:      []config.Sector{{Name: "alpha", Path: "/tmp/a"}},
	}
	base := time.Now()
	sessions := []state.Session{
		{ID: "1", Sector: "alpha", Agent: "claude", Title: "task-one", RawState: state.StateWorking, CreatedAt: base},
		{ID: "2", Sector: "alpha", Agent: "codex", Title: "", RawState: state.StateIdle, CreatedAt: base.Add(time.Second)},
		{ID: "3", Sector: "alpha", Agent: "agy", Title: "", RawState: state.StateErr, Reason: "network", CreatedAt: base.Add(2 * time.Second)},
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
	if !strings.Contains(view1, "▸ alpha") || !strings.Contains(view1, "█ ▸ ✻ task-one") {
		t.Fatalf("expected active workspace and first card on startup:\n%s", view1)
	}
	for _, want := range []string{"✻", "◈", "✦"} {
		if !strings.Contains(view1, want) {
			t.Fatalf("expected agent icon %q in view:\n%s", want, view1)
		}
	}
	if strings.Contains(view1, "✦ new") || strings.Contains(view1, "◈ new") {
		t.Fatalf("expected untitled sessions not to display a placeholder title:\n%s", view1)
	}

	// Pressing j moves focus highlight to the second card.
	um, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	m = um.(tui.Model)
	view2 := m.View()
	for _, want := range []string{"█ ▸ ◈", "█   – codex", "│   ⠋ claude", "│   × agy · network"} {
		if !strings.Contains(view2, want) {
			t.Fatalf("expected %q with the idle card focused:\n%s", want, view2)
		}
	}
	if strings.Count(view2, "█ ▸") != 1 {
		t.Fatalf("only the idle card should have the cursor:\n%s", view2)
	}
	m, _ = boardKey(m, `ctrl+\`)
	if !strings.Contains(m.View(), "█ ▸ ◈") {
		t.Fatal("Ctrl+backslash moved focus away from the current card on the board")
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
	for i := range 13 {
		id := fmt.Sprintf("task-%d", i)
		s := state.Session{ID: id, Sector: "api", Agent: "codex", Title: id, CreatedAt: base.Add(time.Duration(i) * time.Second)}
		if i < 5 {
			s.SetAsk("")
		} else {
			s.SetPerm("")
		}
		if err := store.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	m := tui.New(cfg, "", store)
	t.Cleanup(m.Close)
	resize := func(width, height int) {
		updated, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
		m = updated.(tui.Model)
	}
	resize(80, 28)
	m, _ = boardKey(m, "right")
	for _, width := range []int{80, 104} {
		resize(width, 28)
		view := ansi.Strip(m.View())
		lines := strings.Split(view, "\n")
		top := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, "▸ api") })
		if top < 0 || top+2 >= len(lines) {
			t.Fatalf("at width %d, missing wrapped api workspace:\n%s", width, view)
		}
		header := strings.Split(lines[top], "│")
		if len(header) < 3 || !strings.Contains(header[0], "atc") || !strings.Contains(header[2], "web") {
			t.Fatalf("at width %d, expected neighboring names on the first line:\n%s", width, view)
		}
		label, tail, found := strings.Cut(header[1], "! ! ! ! !")
		if !found || strings.TrimSpace(label) != "▸ api" || strings.TrimSpace(tail) != "" {
			t.Fatalf("at width %d, expected five markers beside api:\n%s", width, view)
		}
		for i, want := range []string{"? ? ? ? ?", "? ? ?"} {
			cells := strings.Split(lines[top+i+1], "│")
			if len(cells) != len(header) {
				t.Fatalf("at width %d, dividers missing on continuation line %d:\n%s", width, i+1, view)
			}
			for col, cell := range cells {
				content := ""
				if col == 1 {
					content = strings.Repeat(" ", lipgloss.Width(label)) + want
				}
				if strings.TrimRight(cell, " ") != content || lipgloss.Width(cell) != lipgloss.Width(header[col]) {
					t.Fatalf("at width %d, misaligned continuation in column %d:\n%s", width, col, view)
				}
			}
		}
	}
	resize(100, 28)
	view := m.View()
	mapPart, _, ok := strings.Cut(view, "api  13 agents")
	if !ok || strings.Count(mapPart, "!") != 5 || strings.Count(mapPart, "?") != 8 {
		t.Fatalf("expected all thirteen agent markers for api after resizing:\n%s", view)
	}
	for _, sector := range cfg.Sectors {
		if !strings.Contains(mapPart, sector.Name) {
			t.Fatalf("workspace %q missing on map:\n%s", sector.Name, view)
		}
	}
	for _, step := range []struct{ key, focus string }{
		{"9", "▸ worker"}, {"right", "▸ cli"}, {"2", "█ ▸ ◈ task-0"},
	} {
		m, _ = boardKey(m, step.key)
		if view := m.View(); !strings.Contains(view, step.focus) {
			t.Fatalf("after %q expected %q:\n%s", step.key, step.focus, view)
		}
	}
	m, _ = boardKey(m, "j")
	if !strings.Contains(m.View(), "█ ▸ ◈ task-1") {
		t.Fatal("expected the second api card in the four-column map")
	}
	resize(52, 22)
	m, _ = boardKey(m, "k")
	if !strings.Contains(m.View(), "█ ▸ ◈ task-0") {
		t.Fatalf("expected the first api card after reflow to two columns:\n%s", m.View())
	}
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

func TestSelectingWideWorkspaceNameKeepsMarkersOnOneLine(t *testing.T) {
	const name = "👩‍💻👩‍💻hooks"
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		s := state.Session{ID: fmt.Sprint(i), Sector: name, Agent: "codex"}
		s.SetAsk("")
		if err := store.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Config{Sectors: []config.Sector{{Name: "main"}, {Name: name}}}
	m := tui.New(cfg, "", store)
	t.Cleanup(m.Close)
	resized, _ := m.Update(tea.WindowSizeMsg{Width: 104, Height: 24})
	m = resized.(tui.Model)
	for _, key := range []string{"1", "2", "down"} {
		m, _ = boardKey(m, key)
		view := ansi.Strip(m.View())
		_, after, found := strings.Cut(view, name)
		row, _, _ := strings.Cut(after, "\n")
		if !found || strings.TrimSpace(row) != "! ! ! ! !" {
			t.Fatalf("after %q expected all five markers beside %s:\n%s", key, name, view)
		}
	}
}

func TestWorkspaceOverviewShowsFullNamesWithSeparatedMarkers(t *testing.T) {
	names := []string{"web", "billing-reconciliation-staging", "billing-reconciliation-production"}
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var cfg config.Config
	for _, name := range names {
		cfg.Sectors = append(cfg.Sectors, config.Sector{Name: name})
		s := state.Session{ID: name, Sector: name, Agent: "codex", Title: name}
		s.SetAsk("")
		if err := store.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	m := tui.New(cfg, "", store)
	t.Cleanup(m.Close)
	for _, width := range []int{120, 80, 48} {
		updated, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: 24})
		m = updated.(tui.Model)
		m, _ = boardKey(m, "3")
		view := ansi.Strip(m.View())
		sections := strings.Split(view, strings.Repeat("─", width-4))
		if len(sections) < 4 {
			t.Fatalf("missing workspace overview at width %d:\n%s", width, view)
		}
		overview := sections[1]
		if strings.ContainsAny(overview, "123456789…") || !strings.Contains(overview, "▸ "+names[2]) {
			t.Fatalf("expected unnumbered names and direct selection at width %d:\n%s", width, overview)
		}
		for _, name := range names {
			_, after, ok := strings.Cut(overview, name)
			line, _, _ := strings.Cut(after, "\n")
			if !ok || !strings.HasPrefix(line, "  ") || !strings.HasPrefix(strings.TrimLeft(line, " "), "!") {
				t.Fatalf("expected the full name %q and a gap before its marker at width %d:\n%s", name, width, overview)
			}
		}
	}
}

func TestWorkspaceNameWiderThanTerminalWraps(t *testing.T) {
	const name = "结算平台👩‍💻-staging-east"
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := state.Session{ID: "one", Sector: name, Agent: "codex", Title: "work"}
	s.SetAsk("")
	if err := store.Save(s); err != nil {
		t.Fatal(err)
	}
	m := tui.New(config.Config{Sectors: []config.Sector{{Name: name}}}, "", store)
	t.Cleanup(m.Close)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 18, Height: 22})
	view := ansi.Strip(updated.View())
	sections := strings.Split(view, strings.Repeat("─", 14))
	if len(sections) < 4 {
		t.Fatalf("missing workspace overview:\n%s", view)
	}
	joinRows := func(s string) string { return strings.Join(strings.Fields(s), "") }
	if joinRows(sections[1]) != "▸"+name+"!" || !strings.HasPrefix(joinRows(sections[2]), name) {
		t.Fatalf("expected the complete wrapped name in the overview and card header:\n%s", view)
	}
	if lipgloss.Width(view) != 18 || lipgloss.Height(view) != 22 || !strings.Contains(view, "█ ▸ ◈ work") {
		t.Fatalf("selected card must remain visible in the narrow terminal:\n%s", view)
	}
}

func TestShortBoardShowsFullWorkspaceNameAndAvailableAction(t *testing.T) {
	const name = "billing-reconciliation-production"
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := tui.New(config.Config{Sectors: []config.Sector{{Name: name}}}, "", store)
	t.Cleanup(m.Close)
	check := func(width, height int, action string) {
		t.Helper()
		updated, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
		view := ansi.Strip(updated.View())
		text := strings.Join(strings.Fields(view), "")
		if !strings.Contains(text, name) || !strings.Contains(text, action) {
			t.Fatalf("expected full name and %q at %dx%d:\n%s", action, width, height, view)
		}
	}
	check(30, 9, "empty·pressn")
	check(17, 11, "empty·pressn")
	if err := store.Save(state.Session{ID: "one", Sector: name, Agent: "codex", Title: "work"}); err != nil {
		t.Fatal(err)
	}
	updated, _ := m.Update(tui.SessionsChangedMsg{})
	m = updated.(tui.Model)
	check(30, 9, "█▸◈work")
}

func TestDirectionalFocusAndTabCycling(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{}
	for _, name := range strings.Fields("alpha beta gamma delta epsilon") {
		cfg.Sectors = append(cfg.Sectors, config.Sector{Name: name})
	}
	for _, task := range []state.Session{
		{ID: "1", Sector: "beta", Title: "first", Agent: "codex"},
		{ID: "2", Sector: "beta", Title: "second", Agent: "codex"},
		{ID: "3", Sector: "epsilon", Title: "last-row", Agent: "codex"},
	} {
		if err := store.Save(task); err != nil {
			t.Fatal(err)
		}
	}
	m := tui.New(cfg, "", store)
	defer m.Close()
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m = updated.(tui.Model) // four workspaces on the first row, epsilon below alpha
	for _, step := range []struct{ key, focus string }{
		{"enter", "empty · press n"}, {"down", "▸ alpha"}, {"shift+tab", "▸ alpha"},
		{"l", "█ ▸ ◈ first"}, {"up", "█ ▸ ◈ first"},
		{"shift+tab", "█ ▸ ◈ second"}, {"tab", "█ ▸ ◈ first"},
		{"tab", "█ ▸ ◈ second"}, {"down", "█ ▸ ◈ second"},
		{"k", "█ ▸ ◈ first"}, {"k", "█ ▸ ◈ first"}, {"j", "█ ▸ ◈ second"},
		{"2", "█ ▸ ◈ first"}, {"9", "█ ▸ ◈ last-row"}, // first card, even on a repeated workspace
		{"3", "▸ gamma"}, {"5", "█ ▸ ◈ last-row"},
	} {
		var cmd tea.Cmd
		m, cmd = boardKey(m, step.key)
		if cmd != nil || !strings.Contains(m.View(), step.focus) {
			t.Fatalf("after %q expected %q without launching an agent:\n%s", step.key, step.focus, m.View())
		}
	}
	if err := store.Delete("3"); err != nil {
		t.Fatal(err)
	}
	updated, _ = m.Update(tui.SessionsChangedMsg{})
	m = updated.(tui.Model)
	m, _ = boardKey(m, "tab")
	if view := m.View(); !strings.Contains(view, "▸ epsilon") || !strings.Contains(view, "empty · press n") {
		t.Fatalf("expected to stay in the empty workspace after the last card disappeared:\n%s", view)
	}
}

func TestWorkspaceSwitchFocusesFirstSessionByStatus(t *testing.T) {
	for _, tc := range []struct {
		states string // current card order
		want   int    // one-based card number
	}{
		{"seen idle working err perm ask ready ready", 7},
		{"seen working err ask perm", 4},
		{"idle working err perm ask", 4},
		{"idle working err err", 3},
		{"seen idle working working", 3},
		{"idle idle", 1},
	} {
		t.Run(tc.states, func(t *testing.T) {
			store, err := state.NewStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			for i, status := range strings.Fields(tc.states) {
				title := fmt.Sprintf("card-%d", i+1)
				s := state.Session{ID: title, Title: title, Sector: "target", Agent: "codex", CreatedAt: time.Unix(int64(i), 0)}
				switch status {
				case "ready", "seen":
					s.SetReady(s.CreatedAt)
					if status == "seen" {
						s.MarkSeen()
					}
				case "ask":
					s.SetAsk("")
				case "perm":
					s.SetPerm("")
				case "err":
					s.SetErr("")
				case "working":
					s.SetWorking()
				case "idle":
					s.SetIdle()
				default:
					t.Fatalf("unknown fixture state %q", status)
				}
				if err := store.Save(s); err != nil {
					t.Fatal(err)
				}
			}
			cfg := config.Config{Sectors: []config.Sector{{Name: "start"}, {Name: "target"}}}
			m := tui.New(cfg, "", store)
			t.Cleanup(m.Close)
			updated, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
			m, cmd := boardKey(updated.(tui.Model), "right")
			want := fmt.Sprintf("█ ▸ ◈ card-%d", tc.want)
			if cmd != nil || !strings.Contains(m.View(), want) {
				t.Fatalf("expected %q without attaching:\n%s", want, m.View())
			}
			if tc.want > 1 {
				m, _ = boardKey(m, "up")
				if !strings.Contains(m.View(), fmt.Sprintf("█ ▸ ◈ card-%d", tc.want-1)) {
					t.Fatalf("workspace switch reordered cards:\n%s", m.View())
				}
			}
		})
	}
}

func TestWorkspaceFocusChangesOnSelectionNotRefresh(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first := state.Session{ID: "first", Title: "first", Sector: "target", Agent: "codex"}
	second := state.Session{ID: "second", Title: "second", Sector: "target", Agent: "codex", CreatedAt: time.Now()}
	second.SetWorking()
	for _, s := range []state.Session{first, second} {
		if err := store.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Config{Sectors: []config.Sector{{Name: "start"}, {Name: "target"}}}
	m := tui.New(cfg, "", store)
	t.Cleanup(m.Close)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m, _ = boardKey(updated.(tui.Model), "2")
	first.SetReady(time.Now())
	if err := store.Save(first); err != nil {
		t.Fatal(err)
	}
	updated, _ = m.Update(tui.SessionsChangedMsg{})
	m = updated.(tui.Model)
	if view := m.View(); !strings.Contains(view, "█ ▸ ◈ second") || !strings.Contains(view, "codex · ready") {
		t.Fatalf("new completion should be visible without moving focus:\n%s", view)
	}
	m, _ = boardKey(m, "1")
	m, cmd := boardKey(m, "2")
	if view := m.View(); cmd != nil || !strings.Contains(view, "█ ▸ ◈ first") || !strings.Contains(view, "codex · ready") {
		t.Fatalf("switching back should select the unread card without opening or acknowledging it:\n%s", view)
	}
}

func TestHorizontalKeysSwitchWorkspacesFromCards(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Sectors: []config.Sector{{Name: "empty"}, {Name: "api"}, {Name: "web"}}}
	for _, sector := range []string{"api", "web"} {
		for i := 1; i <= 2; i++ {
			title := fmt.Sprintf("%s-%d", sector, i)
			if err := store.Save(state.Session{ID: title, Sector: sector, Agent: "codex", Title: title, CreatedAt: time.Unix(int64(i), 0)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	m := tui.New(cfg, "", store)
	t.Cleanup(m.Close)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 52, Height: 30}) // web starts a new map row
	m = updated.(tui.Model)
	for _, step := range []struct{ key, focus string }{
		{"2", "█ ▸ ◈ api-1"}, {"down", "█ ▸ ◈ api-2"},
		{"right", "█ ▸ ◈ web-1"}, {"down", "█ ▸ ◈ web-2"},
		{"right", "█ ▸ ◈ web-2"}, // no workspace beyond web
		{"left", "█ ▸ ◈ api-1"}, {"l", "█ ▸ ◈ web-1"}, {"h", "█ ▸ ◈ api-1"},
		{"left", "▸ empty"}, {"right", "█ ▸ ◈ api-1"},
	} {
		var cmd tea.Cmd
		m, cmd = boardKey(m, step.key)
		if cmd != nil || !strings.Contains(m.View(), step.focus) {
			t.Fatalf("after %q expected %q without launching an agent:\n%s", step.key, step.focus, m.View())
		}
	}
	updated, _ = m.Update(tea.WindowSizeMsg{Width: 52, Height: 9})
	m = updated.(tui.Model)
	m, _ = boardKey(m, "right")
	if view := m.View(); !strings.Contains(view, "web  2 agents") || !strings.Contains(view, "█ ▸ ◈ web-1") {
		t.Fatalf("expected the active workspace and card in a short terminal:\n%s", view)
	}
	updated, _ = m.Update(tea.WindowSizeMsg{Width: 52, Height: 7})
	m = updated.(tui.Model)
	m, _ = boardKey(m, "down")
	if view := m.View(); !strings.Contains(view, "█ ▸ ◈ web-2") {
		t.Fatalf("expected the selected card to remain visible with one body row:\n%s", view)
	}
}
