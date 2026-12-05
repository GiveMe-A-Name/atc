package tui_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/qixuan/atc/internal/config"
	"github.com/qixuan/atc/internal/state"
	"github.com/qixuan/atc/internal/tui"
)

func TestShellHintVisibleWithAndWithoutCards(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session := state.Session{
		ID: "s1", Sector: "alpha", Agent: "claude", Title: "shell-task",
	}
	session.SetIdle()
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Sectors: []config.Sector{{Name: "empty", Path: t.TempDir()}, {Name: "alpha", Path: t.TempDir()}},
	}
	m := tui.New(cfg, "", store)
	defer m.Close()
	um, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = um.(tui.Model)

	if view := m.View(); !strings.Contains(view, "Ctrl+/ shell") {
		t.Fatalf("expected 'Ctrl+/ shell' hint in an empty workspace:\n%s", view)
	}
	m, _ = boardKey(m, "right")
	if view := m.View(); !strings.Contains(view, "█ ▸ ✻ shell-task") || !strings.Contains(view, "Ctrl+/ shell") {
		t.Fatalf("expected the selected card and 'Ctrl+/ shell' hint:\n%s", view)
	}
}

func TestOpenShellValidationErrors(t *testing.T) {
	t.Run("no sectors", func(t *testing.T) {
		store, err := state.NewStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		m := tui.New(config.Config{}, "", store)
		defer m.Close()
		um, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
		m = um.(tui.Model)

		var cmd tea.Cmd
		m, cmd = boardKey(m, "ctrl+/")
		if cmd != nil {
			t.Fatalf("expected nil cmd when no sectors exist, got %v", cmd)
		}
		if view := m.View(); !strings.Contains(view, "no sectors") {
			t.Fatalf("expected no sectors status message:\n%s", view)
		}
	})

	t.Run("missing workspace path", func(t *testing.T) {
		store, err := state.NewStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		missing := filepath.Join(t.TempDir(), "missing")
		m := tui.New(config.Config{
			Sectors: []config.Sector{{Name: "ghost", Path: missing}},
		}, "", store)
		defer m.Close()
		um, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
		m = um.(tui.Model)

		var cmd tea.Cmd
		m, cmd = boardKey(m, "ctrl+/")
		if cmd != nil {
			t.Fatalf("expected nil cmd for missing workspace, got %v", cmd)
		}
		if view := m.View(); !strings.Contains(view, "workspace not found") {
			t.Fatalf("expected workspace not found error:\n%s", view)
		}
	})

	t.Run("workspace path is file", func(t *testing.T) {
		store, err := state.NewStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		filePath := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(filePath, []byte("hi"), 0o600); err != nil {
			t.Fatal(err)
		}
		m := tui.New(config.Config{
			Sectors: []config.Sector{{Name: "filews", Path: filePath}},
		}, "", store)
		defer m.Close()
		um, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
		m = um.(tui.Model)

		var cmd tea.Cmd
		m, cmd = boardKey(m, "ctrl+/")
		if cmd != nil {
			t.Fatalf("expected nil cmd when workspace path is a file, got %v", cmd)
		}
		if view := m.View(); !strings.Contains(view, "not a directory") {
			t.Fatalf("expected not a directory error:\n%s", view)
		}
	})

	t.Run("missing shell binary", func(t *testing.T) {
		store, err := state.NewStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("SHELL", filepath.Join(t.TempDir(), "no-such-shell"))
		m := tui.New(config.Config{
			Sectors: []config.Sector{{Name: "alpha", Path: t.TempDir()}},
		}, "", store)
		defer m.Close()
		um, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
		m = um.(tui.Model)

		var cmd tea.Cmd
		m, cmd = boardKey(m, "ctrl+/")
		if cmd != nil {
			t.Fatalf("expected nil cmd for nonexistent SHELL, got %v", cmd)
		}
		if view := m.View(); !strings.Contains(view, "shell not found") {
			t.Fatalf("expected shell not found error:\n%s", view)
		}
	})
}

func TestOpenShellWithAndWithoutCardsCreatesNoSession(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now()
	session := state.Session{
		ID: "s1", Sector: "alpha", Agent: "claude", Title: "existing-task",
		CreatedAt: base,
	}
	session.SetIdle()
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Sectors: []config.Sector{
			{Name: "alpha", Path: t.TempDir()},
			{Name: "beta", Path: t.TempDir()},
		},
	}
	m := tui.New(cfg, "", store)
	defer m.Close()
	um, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = um.(tui.Model)

	// Bare 't' must no longer open the shell.
	var cmd tea.Cmd
	m, cmd = boardKey(m, "t")
	if cmd != nil {
		t.Fatalf("expected bare 't' to be a no-op, got %v", cmd)
	}

	m, _ = boardKey(m, "2")
	m, cmd = boardKey(m, "ctrl+/")
	if cmd == nil {
		t.Fatal("expected shell exec command from the empty workspace")
	}

	// Press Ctrl+/ while focused on a card.
	m, _ = boardKey(m, "1")
	if view := m.View(); !strings.Contains(view, "█ ▸ ✻ existing-task") {
		t.Fatalf("expected existing-task to have focus before opening the shell:\n%s", view)
	}
	m, cmd = boardKey(m, "ctrl+/")
	if cmd == nil {
		t.Fatal("expected shell exec command from cards focus")
	}

	all, err := store.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 || all[0].ID != "s1" {
		t.Fatalf("expected opening shell not to create sessions, got %+v", all)
	}
}

func TestShellDoneRefreshesPreservesFocusAndIgnoresExitError(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now()
	for i, id := range []string{"a1", "a2"} {
		session := state.Session{
			ID: id, Sector: "alpha", Agent: "claude", Title: "task-" + id,
			CreatedAt: base.Add(time.Duration(i) * time.Second),
		}
		session.SetIdle()
		if err := store.Save(session); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Config{
		Sectors: []config.Sector{{Name: "alpha", Path: t.TempDir()}},
	}
	m := tui.New(cfg, "", store)
	defer m.Close()
	um, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = um.(tui.Model)

	// Focus second card.
	m, _ = boardKey(m, "j")
	if !strings.Contains(m.View(), "█ ▸ ✻ task-a2") {
		t.Fatalf("expected task-a2 focused:\n%s", m.View())
	}

	// Simulate an agent changing state while the user was in the temporary shell,
	// and the shell exiting with non-zero status (e.g. last command failed before Ctrl-D).
	if _, err := store.Update("a2", func(s *state.Session) {
		s.Title = "task-a2-updated"
	}); err != nil {
		t.Fatal(err)
	}
	exitErr := exec.Command("/bin/sh", "-c", "exit 1").Run()
	if exitErr == nil {
		t.Fatal("expected non-zero exit error")
	}
	um, _ = m.Update(tui.ShellDoneMsg{Err: exitErr})
	m = um.(tui.Model)

	view := m.View()
	if strings.Contains(view, "exit status") {
		t.Fatalf("expected non-zero shell exit to return silently:\n%s", view)
	}
	if !strings.Contains(view, "█ ▸ ✻ task-a2-updated") {
		t.Fatalf("expected refreshed title with card focus preserved:\n%s", view)
	}
	if !strings.Contains(view, "Ctrl+/ shell") {
		t.Fatalf("expected normal bottom bar hints after silent exit:\n%s", view)
	}

	// Non-ExitError startup errors must still surface in the status bar.
	um, _ = m.Update(tui.ShellDoneMsg{Err: errors.New("exec failed")})
	m = um.(tui.Model)
	if !strings.Contains(m.View(), "exec failed") {
		t.Fatalf("expected non-exit error to surface in status bar:\n%s", m.View())
	}
}

func TestCtrlSlashIgnoredInModalModes(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session := state.Session{
		ID: "s1", Sector: "alpha", Agent: "claude", Title: "modal-task",
	}
	session.SetIdle()
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Sectors: []config.Sector{{Name: "alpha", Path: t.TempDir()}},
	}

	t.Run("spawn mode", func(t *testing.T) {
		m := tui.New(cfg, "", store)
		defer m.Close()
		um, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
		m = um.(tui.Model)
		m, _ = boardKey(m, "n")
		var cmd tea.Cmd
		m, cmd = boardKey(m, "ctrl+/")
		if cmd != nil {
			t.Fatalf("expected nil cmd in spawn mode, got %v", cmd)
		}
	})

	t.Run("add sector mode", func(t *testing.T) {
		m := tui.New(cfg, "", store)
		defer m.Close()
		um, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
		m = um.(tui.Model)
		m, _ = boardKey(m, "N")
		var cmd tea.Cmd
		m, cmd = boardKey(m, "ctrl+/")
		if cmd != nil {
			t.Fatalf("expected nil cmd in add-sector mode, got %v", cmd)
		}
	})

	t.Run("confirm close mode", func(t *testing.T) {
		m := tui.New(cfg, "", store)
		defer m.Close()
		um, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
		m = um.(tui.Model)
		m, _ = boardKey(m, "d")
		var cmd tea.Cmd
		m, cmd = boardKey(m, "ctrl+/")
		if cmd != nil {
			t.Fatalf("expected nil cmd in confirm-close mode, got %v", cmd)
		}
	})
}
