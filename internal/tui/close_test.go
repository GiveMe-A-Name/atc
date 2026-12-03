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

func newCloseTestModel(t *testing.T) (tui.Model, *state.Store, string) {
	t.Helper()
	// Stub tmux so these tests cannot terminate any real agent sessions.
	binDir := t.TempDir()
	logPath := filepath.Join(binDir, "tmux.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$ATC_TEST_TMUX_LOG\"\n" +
		"if [ \"$ATC_TEST_TMUX_FAIL\" = 1 ]; then\n" +
		"  printf '%s\\n' 'permission denied' >&2\n  exit 1\nfi\n"
	if err := os.WriteFile(filepath.Join(binDir, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	t.Setenv("ATC_TEST_TMUX_LOG", logPath)
	t.Setenv("ATC_TEST_TMUX_FAIL", "")

	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now()
	for i, id := range []string{"first", "second"} {
		if err := store.Save(state.Session{
			ID: id, Sector: "alpha", Agent: "codex", Title: "task-" + id,
			TmuxTarget: "atc-" + id, RawState: state.StateWorking,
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

func closeTestKey(m tui.Model, key string) (tui.Model, tea.Cmd) {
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

func assertNoCloseCommand(t *testing.T, logPath string) {
	t.Helper()
	if data, err := os.ReadFile(logPath); !os.IsNotExist(err) {
		t.Fatalf("expected no tmux invocation, got %q (error: %v)", data, err)
	}
}

func TestCloseAgentRequiresConfirmation(t *testing.T) {
	m, store, logPath := newCloseTestModel(t)
	m, cmd := closeTestKey(m, "x")
	if cmd != nil {
		t.Fatalf("expected confirmation dialog without immediate command, got %v", cmd)
	}
	if _, err := store.Load("first"); err != nil {
		t.Fatalf("session removed before confirmation: %v", err)
	}
	assertNoCloseCommand(t, logPath)
	view := m.View()
	for _, want := range []string{"Close agent?", "codex · first", "The agent process will stop.", "[ Cancel ]", "[ Close ]", "Esc/n"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q in confirmation dialog:\n%s", want, view)
		}
	}
	// Repeated delete and navigation keys must not bypass or change the target.
	for _, key := range []string{"x", "j"} {
		m, _ = closeTestKey(m, key)
		v := m.View()
		if !strings.Contains(v, "Close agent?") || !strings.Contains(v, "codex · first") {
			t.Fatalf("key %q changed or dismissed the pending close dialog:\n%s", key, v)
		}
	}
	m, _ = closeTestKey(m, "n")
	if strings.Contains(m.View(), "Close agent?") {
		t.Fatalf("expected 'n' to dismiss dialog:\n%s", m.View())
	}
	if _, err := store.Load("first"); err != nil {
		t.Fatalf("session removed without confirmation: %v", err)
	}
	assertNoCloseCommand(t, logPath)
}

func TestCloseAgentCancellation(t *testing.T) {
	for _, keys := range [][]string{
		{"esc"}, {"n"}, {"N"}, {"q"}, {"ctrl+c"}, {"enter"},
		{"tab", "esc"}, {"tab", "n"}, {"tab", "tab", "enter"},
	} {
		t.Run(strings.Join(keys, "+"), func(t *testing.T) {
			m, store, logPath := newCloseTestModel(t)
			m, _ = closeTestKey(m, "x")
			for _, key := range keys {
				var cmd tea.Cmd
				m, cmd = closeTestKey(m, key)
				if cmd != nil {
					t.Fatalf("cancel key %q unexpectedly returned a command", key)
				}
			}
			if strings.Contains(m.View(), "Close agent?") {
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
		{"y"}, {"Y"}, {"tab", "enter"}, {"shift+tab", "enter"},
		{"h", "enter"}, {"l", "enter"}, {"left", "enter"}, {"right", "enter"},
	} {
		t.Run(strings.Join(keys, "+"), func(t *testing.T) {
			m, store, logPath := newCloseTestModel(t)
			m, _ = closeTestKey(m, "x")
			for _, key := range keys {
				m, _ = closeTestKey(m, key)
			}
			view := m.View()
			if strings.Contains(view, "Close agent?") {
				t.Fatalf("confirmation dialog still visible after confirm:\n%s", view)
			}
			if _, err := store.Load("first"); !os.IsNotExist(err) {
				t.Fatalf("confirmed session not deleted: %v", err)
			}
			if _, err := store.Load("second"); err != nil {
				t.Fatalf("unrelated session removed: %v", err)
			}
			data, err := os.ReadFile(logPath)
			if err != nil || string(data) != "-L atc kill-session -t atc-first\n" {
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
	m, _ = closeTestKey(m, "x")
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
	m, _ = closeTestKey(m, "y")
	if _, err := store.Load("second"); err != nil {
		t.Fatalf("background refresh caused the wrong session to be deleted: %v", err)
	}
	data, err := os.ReadFile(logPath)
	if err != nil || string(data) != "-L atc kill-session -t atc-first\n" {
		t.Fatalf("expected the original tmux target, got %q (error: %v)", data, err)
	}
}

func TestCloseAgentAlreadyRemoved(t *testing.T) {
	m, store, logPath := newCloseTestModel(t)
	m, _ = closeTestKey(m, "x")
	if err := store.Delete("first"); err != nil {
		t.Fatal(err)
	}
	updated, _ := m.Update(tui.SessionsChangedMsg{})
	m = updated.(tui.Model)
	m, _ = closeTestKey(m, "y")
	if strings.Contains(m.View(), "Close agent?") {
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
	t.Setenv("ATC_TEST_TMUX_FAIL", "1")
	m, _ = closeTestKey(m, "x")
	m, _ = closeTestKey(m, "y")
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
	m, _ = closeTestKey(m, "x")
	if strings.Contains(m.View(), "Close agent?") {
		t.Fatalf("expected no dialog for an empty sector:\n%s", m.View())
	}
	assertNoCloseCommand(t, logPath)
}
