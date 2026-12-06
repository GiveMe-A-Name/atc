package tui_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/qixuan/atc/internal/config"
	"github.com/qixuan/atc/internal/state"
	"github.com/qixuan/atc/internal/tui"
)

func newCloseTestModel(t *testing.T) (tui.Model, *state.Store, string) {
	t.Helper()
	// Stub zmx so these tests cannot terminate any real agent sessions.
	binDir := t.TempDir()
	logPath := filepath.Join(binDir, "zmx.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$ATC_TEST_ZMX_LOG\"\n" +
		"if [ \"$ATC_TEST_ZMX_FAIL\" = 1 ]; then\n" +
		"  printf '%s\\n' 'permission denied' >&2\n  exit 1\nfi\n"
	if err := os.WriteFile(filepath.Join(binDir, "zmx"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	t.Setenv("ATC_TEST_ZMX_LOG", logPath)
	t.Setenv("ATC_TEST_ZMX_FAIL", "")

	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now()
	for i, id := range []string{"first", "second"} {
		if err := store.Save(state.Session{
			ID: id, Sector: "alpha", Agent: "codex", Title: "task-" + id,
			RawState:  state.StateWorking,
			CreatedAt: base.Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Config{Sectors: []config.Sector{{Name: "alpha", Path: t.TempDir()}}}
	m := tui.New(cfg, "", store)
	t.Cleanup(m.Close)
	return m, store, logPath
}

func assertNoCloseCommand(t *testing.T, logPath string) {
	t.Helper()
	if data, err := os.ReadFile(logPath); !os.IsNotExist(err) {
		t.Fatalf("expected no zmx invocation, got %q (error: %v)", data, err)
	}
}

func TestCloseAgentRequiresConfirmation(t *testing.T) {
	m, store, logPath := newCloseTestModel(t)
	m, _ = boardKey(m, "x")
	if strings.Contains(m.View(), "End session?") {
		t.Fatal("old x binding opened the close dialog")
	}
	m, cmd := boardKey(m, "d")
	if cmd != nil {
		t.Fatalf("expected confirmation dialog without immediate command, got %v", cmd)
	}
	if _, err := store.Load("first"); err != nil {
		t.Fatalf("session removed before confirmation: %v", err)
	}
	assertNoCloseCommand(t, logPath)
	view := strings.Join(strings.Fields(ansi.Strip(m.View())), " ")
	for _, want := range []string{"End session?", "task-first", "codex · first", "The agent process will stop.", "Its session will be removed.", "[ End session ] [ Cancel ]", "Esc/n"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q in confirmation dialog:\n%s", want, view)
		}
	}
	// Repeated delete and navigation keys must not bypass or change the target.
	for _, key := range []string{"d", "j"} {
		m, _ = boardKey(m, key)
		v := m.View()
		if !strings.Contains(v, "End session?") || !strings.Contains(v, "codex · first") {
			t.Fatalf("key %q changed or dismissed the pending close dialog:\n%s", key, v)
		}
	}
	m, _ = boardKey(m, "n")
	if strings.Contains(m.View(), "End session?") {
		t.Fatalf("expected 'n' to dismiss dialog:\n%s", m.View())
	}
	if _, err := store.Load("first"); err != nil {
		t.Fatalf("session removed without confirmation: %v", err)
	}
	assertNoCloseCommand(t, logPath)
}

func TestCloseAgentCancellation(t *testing.T) {
	for _, keys := range [][]string{
		{"esc"}, {"n"}, {"N"}, {"q"}, {"ctrl+c"}, {"tab", "esc"}, {"tab", "n"},
		{"tab", "enter"}, {"shift+tab", "enter"}, {"h", "enter"}, {"l", "enter"},
		{"left", "enter"}, {"right", "enter"},
	} {
		t.Run(strings.Join(keys, "+"), func(t *testing.T) {
			m, store, logPath := newCloseTestModel(t)
			m, _ = boardKey(m, "d")
			for _, key := range keys {
				var cmd tea.Cmd
				m, cmd = boardKey(m, key)
				if cmd != nil {
					t.Fatalf("cancel key %q unexpectedly returned a command", key)
				}
			}
			if strings.Contains(m.View(), "End session?") {
				t.Fatalf("confirmation dialog still visible after cancellation:\n%s", m.View())
			}
			if _, err := store.Load("first"); err != nil {
				t.Fatalf("cancelled session removed: %v", err)
			}
			assertNoCloseCommand(t, logPath)
		})
	}
}

func TestCloseAgentConfirmation(t *testing.T) {
	for _, keys := range [][]string{
		{"enter"}, {"y"}, {"Y"}, {"tab", "y"}, {"tab", "tab", "enter"}, {"right", "left", "enter"},
	} {
		t.Run(strings.Join(keys, "+"), func(t *testing.T) {
			m, store, logPath := newCloseTestModel(t)
			m, _ = boardKey(m, "d")
			for _, key := range keys {
				m, _ = boardKey(m, key)
			}
			view := m.View()
			if strings.Contains(view, "End session?") {
				t.Fatalf("confirmation dialog still visible after confirm:\n%s", view)
			}
			if _, err := store.Load("first"); !os.IsNotExist(err) {
				t.Fatalf("confirmed session not deleted: %v", err)
			}
			if _, err := store.Load("second"); err != nil {
				t.Fatalf("unrelated session removed: %v", err)
			}
			data, err := os.ReadFile(logPath)
			if err != nil || string(data) != "kill atc-first\n" {
				t.Fatalf("expected exactly one kill of the confirmed target, got %q (error: %v)", data, err)
			}
			if !strings.Contains(view, "█ ▸ ◈ task-second") || strings.Contains(view, "task-first") {
				t.Fatalf("expected refreshed view focused on task-second:\n%s", view)
			}
		})
	}
}

func TestCloseAgentPinsTargetAcrossRefresh(t *testing.T) {
	m, store, logPath := newCloseTestModel(t)
	m, _ = boardKey(m, "d")
	// Make the other session move into the same cursor position.
	if _, err := store.Update("first", func(s *state.Session) {
		s.CreatedAt = s.CreatedAt.Add(time.Hour)
	}); err != nil {
		t.Fatal(err)
	}
	updated, _ := m.Update(tui.SessionsChangedMsg{})
	m = updated.(tui.Model)
	if !strings.Contains(m.View(), "codex · first") {
		t.Fatal("dialog lost the original target after refresh")
	}
	m, _ = boardKey(m, "y")
	if _, err := store.Load("second"); err != nil {
		t.Fatalf("background refresh caused the wrong session to be deleted: %v", err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil || string(data) != "kill atc-first\n" {
		t.Fatalf("expected the original zmx target, got %q (error: %v)", data, err)
	}
}

func TestCloseAgentAlreadyRemoved(t *testing.T) {
	m, store, logPath := newCloseTestModel(t)
	m, _ = boardKey(m, "d")
	if err := store.Delete("first"); err != nil {
		t.Fatal(err)
	}
	updated, _ := m.Update(tui.SessionsChangedMsg{})
	m = updated.(tui.Model)
	m, _ = boardKey(m, "y")
	if strings.Contains(m.View(), "End session?") {
		t.Fatalf("expected stale confirmation to close harmlessly:\n%s", m.View())
	}
	if _, err := store.Load("second"); err != nil {
		t.Fatalf("removed the replacement session: %v", err)
	}
	assertNoCloseCommand(t, logPath)
}

func TestCloseAgentKillFailurePreservesSession(t *testing.T) {
	m, store, _ := newCloseTestModel(t)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	m = updated.(tui.Model)
	t.Setenv("ATC_TEST_ZMX_FAIL", "1")
	m, _ = boardKey(m, "d")
	m, _ = boardKey(m, "y")
	if !strings.Contains(m.View(), "permission denied") {
		t.Fatalf("expected kill error reported in view:\n%s", m.View())
	}
	if _, err := store.Load("first"); err != nil {
		t.Fatalf("session record deleted despite failed termination: %v", err)
	}
}

func TestCloseAgentEmptySector(t *testing.T) {
	m, store, logPath := newCloseTestModel(t)
	for _, id := range []string{"first", "second"} {
		if err := store.Delete(id); err != nil {
			t.Fatal(err)
		}
	}
	updated, _ := m.Update(tui.SessionsChangedMsg{})
	m = updated.(tui.Model)
	m, _ = boardKey(m, "d")
	if strings.Contains(m.View(), "End session?") {
		t.Fatalf("expected no dialog for an empty sector:\n%s", m.View())
	}
	assertNoCloseCommand(t, logPath)
}

func TestRemoveWorkspaceConfirmation(t *testing.T) {
	cfg := config.Config{Sectors: []config.Sector{
		{Name: "keep", Path: t.TempDir()},
		{Name: "target", Path: t.TempDir()},
	}}
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := tui.New(cfg, cfgPath, store)
	defer m.Close()
	m, _ = boardKey(m, "right")
	assertSectors := func(want []config.Sector) {
		t.Helper()
		got, err := config.LoadFrom(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Sectors, want) {
			t.Fatalf("unexpected sectors on disk: %+v", got.Sectors)
		}
	}

	m, _ = boardKey(m, "X")
	if !strings.Contains(m.View(), "▸ target") {
		t.Fatalf("old X binding acted on target:\n%s", m.View())
	}
	for _, keys := range [][]string{{"right", "enter"}, {"esc"}, {"n"}} {
		m, _ = boardKey(m, "D")
		m, _ = boardKey(m, "D")
		view := strings.Join(strings.Fields(ansi.Strip(m.View())), " ")
		for _, want := range []string{"Remove workspace?", "target", "[ Remove ] [ Cancel ]"} {
			if !strings.Contains(view, want) {
				t.Fatalf("missing %q in removal dialog:\n%s", want, m.View())
			}
		}
		assertSectors(cfg.Sectors)
		for _, key := range keys {
			m, _ = boardKey(m, key)
		}
		if !strings.Contains(m.View(), "▸ target") {
			t.Fatalf("%v did not return to the selected workspace:\n%s", keys, m.View())
		}
		assertSectors(cfg.Sectors)
	}

	m, _ = boardKey(m, "D")
	// Another board starts a session before the watcher delivers its update.
	if err := store.Save(state.Session{ID: "new-agent", Agent: "codex", Sector: "target"}); err != nil {
		t.Fatal(err)
	}
	m, _ = boardKey(m, "y")
	if !strings.Contains(m.View(), "close active agents in target first") {
		t.Fatalf("expected a nonempty workspace to be protected:\n%s", m.View())
	}
	assertSectors(cfg.Sectors)
	m, _ = boardKey(m, "D")
	if strings.Contains(m.View(), "Remove workspace?") || !strings.Contains(m.View(), "close active agents in target first") {
		t.Fatalf("D on a nonempty workspace should explain why it cannot be removed:\n%s", m.View())
	}

	if err := store.Delete("new-agent"); err != nil {
		t.Fatal(err)
	}
	updated, _ := m.Update(tui.SessionsChangedMsg{})
	m = updated.(tui.Model)
	m, _ = boardKey(m, "D")
	m, _ = boardKey(m, "enter")
	assertSectors(cfg.Sectors[:1])
	if !strings.Contains(m.View(), "▸ keep") {
		t.Fatalf("expected focus on remaining workspace:\n%s", m.View())
	}
	if _, err := os.Stat(cfg.Sectors[1].Path); err != nil {
		t.Fatalf("registered directory after removal: %v", err)
	}
}

func TestRemoveWorkspaceKeepsReplacement(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	cfg := config.Config{Sectors: []config.Sector{{Name: "alpha", Path: t.TempDir()}}}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	m := tui.New(cfg, cfgPath, store)
	defer m.Close()
	m, _ = boardKey(m, "D")
	// The same workspace name was registered for another directory.
	replacement := config.Config{Sectors: []config.Sector{{Name: "alpha", Path: t.TempDir()}}}
	if err := config.Save(cfgPath, replacement); err != nil {
		t.Fatal(err)
	}
	m, _ = boardKey(m, "y")
	got, err := config.LoadFrom(cfgPath)
	if err != nil || !slices.Equal(got.Sectors, replacement.Sectors) {
		t.Fatalf("expected replacement registration to survive: %+v (error: %v)", got.Sectors, err)
	}
	if !strings.Contains(m.View(), "was changed or removed") {
		t.Fatalf("expected the board to explain the stale confirmation:\n%s", m.View())
	}
}

func TestFailedWorkspaceRemovalKeepsRegistration(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires ordinary directory permissions")
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	cfg := config.Config{Sectors: []config.Sector{{Name: "keep-me", Path: t.TempDir()}}}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	board := tui.New(cfg, cfgPath, store)
	defer board.Close()
	if err := os.Chmod(dir, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0755) })
	board, _ = boardKey(board, "D")
	board, _ = boardKey(board, "y")
	if !strings.Contains(board.View(), "▸ keep-me") {
		t.Fatalf("registration disappeared after save failed:\n%s", board.View())
	}
	saved, err := config.LoadFrom(cfgPath)
	if err != nil || !slices.Equal(saved.Sectors, cfg.Sectors) {
		t.Fatalf("saved registrations: %+v, %v", saved.Sectors, err)
	}
}
