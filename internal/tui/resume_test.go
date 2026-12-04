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

func runInitialReconcile(t *testing.T, m tui.Model) tui.Model {
	t.Helper()
	initCmd := m.Init()
	if initCmd == nil {
		t.Fatal("expected Init() command")
	}
	batch, ok := initCmd().(tea.BatchMsg)
	if !ok {
		t.Fatalf("expected tea.BatchMsg from Init(), got %T", initCmd())
	}
	// Run the immediate reconcile command from Init() without waiting on slow timers/watchers.
	ch := make(chan tea.Msg, len(batch))
	for _, cmd := range batch {
		if cmd == nil {
			continue
		}
		go func(c tea.Cmd) {
			if msg := c(); msg != nil {
				ch <- msg
			}
		}(cmd)
	}
	deadline := time.After(250 * time.Millisecond)
	for {
		select {
		case msg := <-ch:
			if _, isTick := msg.(tui.TickMsg); isTick {
				continue
			}
			if _, isChanged := msg.(tui.SessionsChangedMsg); isChanged {
				continue
			}
			updated, _ := m.Update(msg)
			return updated.(tui.Model)
		case <-deadline:
			t.Fatal("timed out waiting for initial reconcile message from Init()")
		}
	}
}

func TestReconcilePreservesResumableSessionsAsIdleAndPrunesEmpty(t *testing.T) {
	// Stub zmx with zero live sessions (simulating post-reboot state).
	binDir := t.TempDir()
	zmxStub := "#!/bin/sh\n" +
		"if [ \"$1\" = list ]; then exit 0; fi\n" +
		"if [ \"$1\" = kill ]; then printf 'error: failed to kill session=%s: SessionNotFound\\n' \"$2\" >&2; exit 1; fi\n" +
		"exit 1\n"
	if err := os.WriteFile(filepath.Join(binDir, "zmx"), []byte(zmxStub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wsDir := t.TempDir()
	old := time.Now().Add(-time.Hour)
	doneAt := old.Add(5 * time.Minute)

	// 1. Working claude session with AgentSessionID -> must survive degraded to idle.
	s1 := state.Session{
		ID: "s1", Sector: "alpha", Agent: "claude", AgentSessionID: "claude-uuid-1",
		Title: "Refactor auth", Cwd: wsDir, CreatedAt: old, UpdatedAt: old,
	}
	s1.SetWorking()

	// 2. Ready codex session with AgentSessionID -> must survive degraded to idle, keeping order.
	s2 := state.Session{
		ID: "s2", Sector: "alpha", Agent: "codex", AgentSessionID: "codex-uuid-2",
		Title: "Fix billing", Cwd: wsDir, CreatedAt: old.Add(time.Minute), UpdatedAt: old,
	}
	s2.SetReady(doneAt)
	s2.SetLastReply("Updated invoice retry logic.")

	// 3. Empty agy session with NO AgentSessionID -> must be cleaned up on reconcile.
	s3 := state.Session{
		ID: "s3", Sector: "alpha", Agent: "agy",
		Title: "Empty draft", Cwd: wsDir, CreatedAt: old.Add(2 * time.Minute), UpdatedAt: old,
	}
	s3.SetIdle()

	// 4. Ask agy session with AgentSessionID -> must survive degraded to idle.
	s4 := state.Session{
		ID: "s4", Sector: "alpha", Agent: "agy", AgentSessionID: "agy-conv-4",
		Title: "Design API", Cwd: wsDir, CreatedAt: old.Add(3 * time.Minute), UpdatedAt: old,
	}
	s4.SetAsk("confirm")

	for _, s := range []state.Session{s1, s2, s3, s4} {
		if err := store.Save(s); err != nil {
			t.Fatal(err)
		}
	}

	cfg := config.Config{
		Agents:  config.DefaultAgents(),
		Sectors: []config.Sector{{Name: "alpha", Path: wsDir}},
	}
	m := tui.New(cfg, "", store)
	t.Cleanup(m.Close)
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	m = updated.(tui.Model)

	m = runInitialReconcile(t, m)

	// Empty session without AgentSessionID must be deleted.
	if _, err := store.Load("s3"); !os.IsNotExist(err) {
		t.Fatalf("expected empty session s3 to be pruned, err=%v", err)
	}

	// All three resumable sessions must survive, degraded to clean idle, with IDs intact.
	for _, want := range []struct{ id, agentID, title string }{
		{"s1", "claude-uuid-1", "Refactor auth"},
		{"s2", "codex-uuid-2", "Fix billing"},
		{"s4", "agy-conv-4", "Design API"},
	} {
		got, err := store.Load(want.id)
		if err != nil {
			t.Fatalf("expected resumable session %s to survive: %v", want.id, err)
		}
		if !got.IsCleanIdle() {
			t.Fatalf("expected %s degraded to clean idle, got %+v", want.id, got)
		}
		if got.AgentSessionID != want.agentID || got.Title != want.title {
			t.Fatalf("expected %s metadata preserved, got %+v", want.id, got)
		}
	}

	view := m.View()
	if strings.Contains(view, "Empty draft") {
		t.Fatalf("pruned empty session still visible:\n%s", view)
	}
	i1 := strings.Index(view, "Refactor auth")
	i2 := strings.Index(view, "Fix billing")
	i4 := strings.Index(view, "Design API")
	if i1 < 0 || i2 < 0 || i4 < 0 || !(i1 < i2 && i2 < i4) {
		t.Fatalf("expected preserved card order (s1 < s2 < s4), got indices %d, %d, %d:\n%s", i1, i2, i4, view)
	}
	if strings.Contains(view, "working") || strings.Contains(view, "confirm") || strings.Contains(view, "ready") {
		t.Fatalf("expected all offline resumable cards degraded to idle:\n%s", view)
	}

	// Closing a dormant session with d -> y must remove it even when no zmx daemon exists.
	m, _ = boardKey(m, "enter") // focus first card (s1)
	m, _ = boardKey(m, "d")
	m, _ = boardKey(m, "y")
	if _, err := store.Load("s1"); !os.IsNotExist(err) {
		t.Fatalf("expected closed dormant session s1 deleted, err=%v", err)
	}
	if strings.Contains(m.View(), "Refactor auth") {
		t.Fatalf("closed dormant session still visible:\n%s", m.View())
	}
}
