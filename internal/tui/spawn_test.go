package tui_test

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/qixuan/atc/internal/config"
	"github.com/qixuan/atc/internal/state"
	"github.com/qixuan/atc/internal/tui"
)

func newSpawnTestModel(t *testing.T, defaultAgent string) (tui.Model, *state.Store, string, string) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alphaDir := t.TempDir()
	betaDir := t.TempDir()
	cfg := config.Config{
		DefaultAgent: defaultAgent,
		Agents:       config.DefaultAgents(),
		Sectors: []config.Sector{
			{Name: "alpha", Path: alphaDir},
			{Name: "beta", Path: betaDir},
		},
	}
	m := tui.New(cfg, "", store)
	t.Cleanup(m.Close)
	um, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	return um.(tui.Model), store, alphaDir, betaDir
}

func TestSpawnDialogRenderingAndHorizontalLayout(t *testing.T) {
	m, store, _, _ := newSpawnTestModel(t, "claude")
	m, cmd := boardKey(m, "n")
	if cmd != nil {
		t.Fatalf("expected nil cmd when opening spawn dialog, got %v", cmd)
	}
	view := m.View()
	for _, want := range []string{
		"New agent",
		"workspace · alpha",
		"[ 1 ✻ claude ]",
		"[ 2 ◈ codex ]",
		"[ 3 ✦ agy ]",
		"[ 4 Cancel ]",
		"Tab/h/l select · Enter accept · 1-4 choose · Esc cancel",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q in spawn dialog:\n%s", want, view)
		}
	}

	// All four options must render horizontally on a single line at normal width.
	foundSingleRow := false
	for _, line := range strings.Split(view, "\n") {
		if strings.Contains(line, "[ 1 ") &&
			strings.Contains(line, "claude ]") &&
			strings.Contains(line, "[ 2 ") &&
			strings.Contains(line, "codex ]") &&
			strings.Contains(line, "[ 3 ") &&
			strings.Contains(line, "agy ]") &&
			strings.Contains(line, "[ 4 Cancel ]") {
			foundSingleRow = true
			break
		}
	}
	if !foundSingleRow {
		t.Fatalf("expected all 4 options on one horizontal row:\n%s", view)
	}

	// Medium narrow width (2x2) and very narrow width (vertical stack) must still render all options.
	for _, width := range []int{46, 34} {
		um, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: 24})
		m = um.(tui.Model)
		narrowView := m.View()
		for _, want := range []string{"New agent", "claude ]", "codex ]", "agy ]", "[ 4 Cancel ]"} {
			if !strings.Contains(narrowView, want) {
				t.Fatalf("expected %q in narrow spawn dialog (width=%d):\n%s", want, width, narrowView)
			}
		}
	}

	sessions, err := store.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 0 {
		t.Fatalf("opening spawn dialog must not create sessions, got %+v", sessions)
	}
}

func TestSpawnDialogEmptySectorsShowsError(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := tui.New(config.Config{}, "", store)
	defer m.Close()
	um, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = um.(tui.Model)

	var cmd tea.Cmd
	m, cmd = boardKey(m, "n")
	if cmd != nil {
		t.Fatalf("expected nil cmd with no sectors, got %v", cmd)
	}
	view := m.View()
	if strings.Contains(view, "New agent") || !strings.Contains(view, "no sectors") {
		t.Fatalf("expected no sectors status message without dialog:\n%s", view)
	}
}

func TestSpawnDialogCancellationAndLegacyLetterKeysIgnored(t *testing.T) {
	// Legacy letter shortcuts (c/x/a) must no longer spawn or dismiss the dialog.
	m, store, _, _ := newSpawnTestModel(t, "claude")
	m, _ = boardKey(m, "n")
	for _, legacy := range []string{"c", "x", "a", "j", "k"} {
		var cmd tea.Cmd
		m, cmd = boardKey(m, legacy)
		if cmd != nil {
			t.Fatalf("key %q unexpectedly triggered a command in spawn dialog", legacy)
		}
		if !strings.Contains(m.View(), "New agent") {
			t.Fatalf("key %q unexpectedly dismissed spawn dialog:\n%s", legacy, m.View())
		}
	}
	sessions, err := store.LoadAll()
	if err != nil || len(sessions) != 0 {
		t.Fatalf("legacy keys must not create sessions, got %+v (err=%v)", sessions, err)
	}

	cancelSeqs := [][]string{
		{"4"},
		{"esc"},
		{"q"},
		{"ctrl+c"},
		{"shift+tab", "enter"},
		{"h", "enter"},
		{"left", "enter"},
		{"tab", "tab", "tab", "enter"},
		{"l", "l", "l", "enter"},
		{"right", "right", "right", "enter"},
	}
	for _, keys := range cancelSeqs {
		t.Run(strings.Join(keys, "+"), func(t *testing.T) {
			m, store, _, _ := newSpawnTestModel(t, "claude")
			m, _ = boardKey(m, "n")
			for _, k := range keys {
				var cmd tea.Cmd
				m, cmd = boardKey(m, k)
				if cmd != nil {
					t.Fatalf("cancel sequence %v unexpectedly returned command on %q", keys, k)
				}
			}
			if strings.Contains(m.View(), "New agent") {
				t.Fatalf("spawn dialog still visible after %v:\n%s", keys, m.View())
			}
			sessions, err := store.LoadAll()
			if err != nil || len(sessions) != 0 {
				t.Fatalf("cancel sequence %v created sessions: %+v (err=%v)", keys, sessions, err)
			}
		})
	}
}

func TestSpawnDialogNumberShortcutsAndHorizontalSelection(t *testing.T) {
	cases := []struct {
		name      string
		keys      []string
		wantAgent string
	}{
		{"direct 1 claude", []string{"1"}, "claude"},
		{"direct 2 codex", []string{"2"}, "codex"},
		{"direct 3 agy", []string{"3"}, "agy"},
		{"default enter claude", []string{"enter"}, "claude"},
		{"tab enter codex", []string{"tab", "enter"}, "codex"},
		{"l enter codex", []string{"l", "enter"}, "codex"},
		{"right right enter agy", []string{"right", "right", "enter"}, "agy"},
		{"wrap right from cancel to claude", []string{"tab", "tab", "tab", "tab", "enter"}, "claude"},
		{"wrap left twice to agy", []string{"h", "h", "enter"}, "agy"},
		{"shift+tab twice to agy", []string{"shift+tab", "shift+tab", "enter"}, "agy"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, store, alphaDir, _ := newSpawnTestModel(t, "claude")
			m, _ = boardKey(m, "n")
			var cmd tea.Cmd
			for _, k := range tc.keys {
				m, cmd = boardKey(m, k)
			}
			if cmd == nil {
				t.Fatalf("expected attach command after %v", tc.keys)
			}
			if strings.Contains(m.View(), "New agent") {
				t.Fatalf("spawn dialog still visible after %v:\n%s", tc.keys, m.View())
			}
			sessions, err := store.LoadAll()
			if err != nil {
				t.Fatal(err)
			}
			if len(sessions) != 1 {
				t.Fatalf("expected 1 created session, got %+v", sessions)
			}
			if sessions[0].Agent != tc.wantAgent || sessions[0].Sector != "alpha" || sessions[0].Cwd != alphaDir {
				t.Fatalf("got session %+v, want agent=%q sector=alpha cwd=%q", sessions[0], tc.wantAgent, alphaDir)
			}
		})
	}
}

func TestSpawnDialogRemembersLastAgentAndTargetsSelectedWorkspace(t *testing.T) {
	m, store, _, betaDir := newSpawnTestModel(t, "codex")
	seen := make(map[string]bool)
	expectNewSession := func(wantAgent string) {
		t.Helper()
		sessions, err := store.LoadAll()
		if err != nil {
			t.Fatal(err)
		}
		var created []state.Session
		for _, s := range sessions {
			if !seen[s.ID] {
				seen[s.ID] = true
				created = append(created, s)
			}
		}
		if len(created) != 1 {
			t.Fatalf("expected 1 new session, got %+v", created)
		}
		if created[0].Agent != wantAgent || created[0].Sector != "beta" || created[0].Cwd != betaDir {
			t.Fatalf("new session = %+v, want agent=%q sector=beta cwd=%q", created[0], wantAgent, betaDir)
		}
	}

	// Move to second workspace (beta) and confirm default_agent (codex) is selected on Enter.
	m, _ = boardKey(m, "l")
	m, _ = boardKey(m, "n")
	if !strings.Contains(m.View(), "workspace · beta") {
		t.Fatalf("expected workspace · beta in spawn dialog:\n%s", m.View())
	}
	var cmd tea.Cmd
	m, cmd = boardKey(m, "enter")
	if cmd == nil {
		t.Fatal("expected attach cmd for default agent")
	}
	expectNewSession("codex")

	// Open again and pick 3 (agy); then open, cancel with 4, open again and press Enter -> must still pick agy.
	m, _ = boardKey(m, "n")
	m, cmd = boardKey(m, "3")
	if cmd == nil {
		t.Fatal("expected attach cmd for agy")
	}
	expectNewSession("agy")

	m, _ = boardKey(m, "n")
	m, cmd = boardKey(m, "4")
	if cmd != nil {
		t.Fatalf("expected nil cmd on cancel, got %v", cmd)
	}
	m, _ = boardKey(m, "n")
	m, cmd = boardKey(m, "enter")
	if cmd == nil {
		t.Fatal("expected attach cmd reusing last agent agy")
	}
	expectNewSession("agy")

	// Unknown or empty DefaultAgent falls back cleanly to claude.
	for _, defaultAgent := range []string{"", "unknown-agent", "  AGY  "} {
		want := "claude"
		if strings.EqualFold(strings.TrimSpace(defaultAgent), "agy") {
			want = "agy"
		}
		t.Run("default="+defaultAgent, func(t *testing.T) {
			m, store, _, _ := newSpawnTestModel(t, defaultAgent)
			m, _ = boardKey(m, "n")
			m, cmd := boardKey(m, "enter")
			if cmd == nil {
				t.Fatal("expected attach cmd on enter")
			}
			sessions, err := store.LoadAll()
			if err != nil || len(sessions) != 1 || sessions[0].Agent != want {
				t.Fatalf("got sessions=%+v err=%v, want single %q session", sessions, err, want)
			}
		})
	}
}
