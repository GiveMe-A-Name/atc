package tui_test

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/qixuan/atc/internal/config"
	"github.com/qixuan/atc/internal/hooks"
	"github.com/qixuan/atc/internal/state"
	"github.com/qixuan/atc/internal/tui"
)

func pressSpace(m tui.Model) (tui.Model, tea.Cmd) {
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeySpace})
	return updated.(tui.Model), cmd
}

func TestSpaceMarksCompletedCardSeenAndRetainsReplyPreview(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("ATC_SESSION_ID", "")

	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now()
	session := state.Session{
		ID:        "s1",
		Sector:    "alpha",
		Agent:     "agy",
		Title:     "提交并创建 PR",
		CreatedAt: base,
		UpdatedAt: base,
	}
	session.SetWorking()
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}

	cfg := config.Config{
		Sectors: []config.Sector{{Name: "alpha", Path: t.TempDir()}},
	}
	m := tui.New(cfg, "", store)
	defer m.Close()
	um, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 24})
	m = um.(tui.Model)

	// A result arriving on the selected card remains unread until acknowledged.
	if _, err := hooks.Handle(store, "agy", "Stop", "s1", strings.NewReader(
		`{"terminationReason":"NO_TOOL_CALL","fullyIdle":true,"last_assistant_message":"已完成提交并创建 PR #2"}`,
	)); err != nil {
		t.Fatal(err)
	}
	um, _ = m.Update(tui.SessionsChangedMsg{})
	m = um.(tui.Model)

	if view := m.View(); !strings.Contains(view, "█   ✓ agy · ready · 已完成提交并创建 PR #2") {
		t.Fatalf("expected unread result on the first refresh:\n%s", view)
	}

	// On a 120-column terminal, Space seen must not clip q quit off the bottom bar.
	um, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = um.(tui.Model)
	readyView := m.View()
	for _, want := range []string{"✦ 提交并创建 PR", "✓ agy · ready · 已完成提交并创建 PR #2", "Space seen", "q quit"} {
		if !strings.Contains(readyView, want) {
			t.Fatalf("expected %q in focused ready card view:\n%s", want, readyView)
		}
	}

	// Press Space to mark seen -> transitions to idle display while retaining the dimmed reply summary.
	m, cmd := pressSpace(m)
	if cmd != nil {
		t.Fatalf("expected nil cmd from Space mark-seen, got %v", cmd)
	}
	got, _ := store.Load("s1")
	if got.Status().RawState != state.StateReady || !got.Status().SeenAfterComplete || got.Status().LastReply != "已完成提交并创建 PR #2" {
		t.Fatalf("expected ready+seen with LastReply retained, got %+v", got)
	}
	idleView := m.View()
	if !strings.Contains(idleView, "█ ▸ ✦ 提交并创建 PR") || !strings.Contains(idleView, "█   – agy · 已完成提交并创建 PR #2") {
		t.Fatalf("expected idle card to retain focus and reply preview:\n%s", idleView)
	}
	if strings.Contains(idleView, "Space seen") || strings.Contains(idleView, "✓ agy") {
		t.Fatalf("expected seen card to clear ready state and Space seen hint:\n%s", idleView)
	}

	// Starting a new turn clears the old reply preview.
	if _, err := hooks.Handle(store, "agy", "PreInvocation", "s1", strings.NewReader(`{"lastUserInput":"继续排查下一个问题"}`)); err != nil {
		t.Fatal(err)
	}
	um, _ = m.Update(tui.SessionsChangedMsg{})
	m = um.(tui.Model)
	workView := m.View()
	if strings.Contains(workView, "已完成提交并创建 PR #2") {
		t.Fatalf("expected new working turn to clear old reply preview:\n%s", workView)
	}
}

func TestSpaceIgnoresNonReadyStates(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now()
	working := state.Session{ID: "work", Sector: "alpha", Agent: "claude", Title: "t-work", CreatedAt: base.Add(time.Second)}
	working.SetWorking()
	ask := state.Session{ID: "ask", Sector: "alpha", Agent: "agy", Title: "t-ask", CreatedAt: base.Add(2 * time.Second)}
	ask.SetAsk("confirm")
	perm := state.Session{ID: "perm", Sector: "alpha", Agent: "claude", Title: "t-perm", CreatedAt: base.Add(3 * time.Second)}
	perm.SetPerm("permission")
	failed := state.Session{ID: "err", Sector: "alpha", Agent: "codex", Title: "t-err", CreatedAt: base.Add(4 * time.Second)}
	failed.SetErr("network")
	seed := []state.Session{working, ask, perm, failed}
	for _, s := range seed {
		if err := store.Save(s); err != nil {
			t.Fatal(err)
		}
	}

	cfg := config.Config{
		Sectors: []config.Sector{{Name: "alpha", Path: t.TempDir()}},
	}
	m := tui.New(cfg, "", store)
	defer m.Close()
	um, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	m = um.(tui.Model)

	// Space must be a no-op on working, ask, perm, and err cards.
	for _, tc := range []struct {
		id, wantState string
	}{
		{"work", state.StateWorking},
		{"ask", state.StateAsk},
		{"perm", state.StatePerm},
		{"err", state.StateErr},
	} {
		if strings.Contains(m.View(), "Space seen") {
			t.Fatalf("did not expect Space seen hint on %s card:\n%s", tc.id, m.View())
		}
		m, _ = pressSpace(m)
		got, _ := store.Load(tc.id)
		if got.Status().RawState != tc.wantState || got.Status().SeenAfterComplete {
			t.Fatalf("Space mutated non-ready session %s: %+v", tc.id, got)
		}
		m, _ = boardKey(m, "j")
	}
}

func TestSpaceOnConcurrentlyRemovedSessionReloadsWithoutError(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	doneAt := time.Now().Add(-time.Minute)
	session := state.Session{
		ID: "gone", Sector: "alpha", Agent: "claude", Title: "vanished",
	}
	session.SetReady(doneAt)
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	m := tui.New(config.Config{
		Sectors: []config.Sector{{Name: "alpha", Path: t.TempDir()}},
	}, "", store)
	defer m.Close()
	um, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = um.(tui.Model)

	// Delete the session out from under the board before pressing Space.
	if err := store.Delete("gone"); err != nil {
		t.Fatal(err)
	}
	m, _ = pressSpace(m)
	view := m.View()
	if strings.Contains(view, "no such file") || strings.Contains(view, "vanished") {
		t.Fatalf("expected vanished session to reload cleanly without OS error:\n%s", view)
	}
}
