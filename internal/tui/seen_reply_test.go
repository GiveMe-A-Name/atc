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
	if err := store.Save(state.Session{
		ID:        "s1",
		Sector:    "alpha",
		Agent:     "agy",
		Title:     "提交并创建 PR",
		RawState:  state.StateWorking,
		CreatedAt: base,
		UpdatedAt: base,
	}); err != nil {
		t.Fatal(err)
	}

	cfg := config.Config{
		SweepMinutes: 20,
		Sectors:      []config.Sector{{Name: "alpha", Path: t.TempDir()}},
	}
	m := tui.New(cfg, "", store)
	defer m.Close()
	um, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 24})
	m = um.(tui.Model)

	// Complete the turn after the board starts so it enters ready_quiet during the active sweep window.
	if _, err := hooks.Handle(store, "agy", "Stop", "s1", strings.NewReader(
		`{"terminationReason":"NO_TOOL_CALL","fullyIdle":true,"last_assistant_message":"已完成提交并创建 PR #2"}`,
	)); err != nil {
		t.Fatal(err)
	}
	um, _ = m.Update(tui.SessionsChangedMsg{})
	m = um.(tui.Model)

	// Before sweep, card is in ready_quiet and already shows the reply preview on line 2.
	if view := m.View(); !strings.Contains(view, "✓ agy · 已完成提交并创建 PR #2") {
		t.Fatalf("expected quiet ready reply preview:\n%s", view)
	}

	// Space in map focus must not mark the card seen.
	m, _ = pressSpace(m)
	got, _ := store.Load("s1")
	if got.SeenAfterComplete {
		t.Fatal("Space in map focus should not mark card seen")
	}

	// Advance past sweep so the card lifts into ready.
	um, _ = m.Update(tui.TickMsg(time.Now().Add(21 * time.Minute)))
	m = um.(tui.Model)
	m, _ = boardKey(m, "enter") // focus first card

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
	got, _ = store.Load("s1")
	if got.RawState != state.StateReady || !got.SeenAfterComplete || got.LastReply != "已完成提交并创建 PR #2" {
		t.Fatalf("expected ready+seen with LastReply retained, got %+v", got)
	}
	idleView := m.View()
	if !strings.Contains(idleView, "– agy · 已完成提交并创建 PR #2") {
		t.Fatalf("expected idle card to retain reply preview:\n%s", idleView)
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

func TestSpaceMarksReadyQuietAndIgnoresNonReadyStates(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now()
	futureDone := base.Add(time.Minute)
	seed := []state.Session{
		{ID: "quiet", Sector: "alpha", Agent: "claude", Title: "t-quiet", RawState: state.StateReady, CompletedAt: &futureDone, LastReply: "Done quietly", CreatedAt: base},
		{ID: "work", Sector: "alpha", Agent: "claude", Title: "t-work", RawState: state.StateWorking, CreatedAt: base.Add(time.Second)},
		{ID: "ask", Sector: "alpha", Agent: "agy", Title: "t-ask", RawState: state.StateAsk, Reason: "confirm", CreatedAt: base.Add(2 * time.Second)},
		{ID: "perm", Sector: "alpha", Agent: "claude", Title: "t-perm", RawState: state.StatePerm, Reason: "permission", CreatedAt: base.Add(3 * time.Second)},
		{ID: "err", Sector: "alpha", Agent: "codex", Title: "t-err", RawState: state.StateErr, Reason: "network", CreatedAt: base.Add(4 * time.Second)},
	}
	for _, s := range seed {
		if err := store.Save(s); err != nil {
			t.Fatal(err)
		}
	}

	cfg := config.Config{
		SweepMinutes: 20,
		Sectors:      []config.Sector{{Name: "alpha", Path: t.TempDir()}},
	}
	m := tui.New(cfg, "", store)
	defer m.Close()
	um, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	m = um.(tui.Model)
	m, _ = boardKey(m, "enter") // focus quiet card

	// Space marks ready_quiet seen immediately.
	if !strings.Contains(m.View(), "Space seen") {
		t.Fatalf("expected Space seen hint on ready_quiet card:\n%s", m.View())
	}
	m, _ = pressSpace(m)
	gotQuiet, _ := store.Load("quiet")
	if !gotQuiet.SeenAfterComplete {
		t.Fatalf("expected Space to mark ready_quiet seen: %+v", gotQuiet)
	}
	if !strings.Contains(m.View(), "– claude · Done quietly") {
		t.Fatalf("expected ready_quiet reply preserved after marking seen:\n%s", m.View())
	}

	// Space must be a no-op on working, ask, perm, and err cards.
	for _, tc := range []struct {
		id, wantState string
	}{
		{"work", state.StateWorking},
		{"ask", state.StateAsk},
		{"perm", state.StatePerm},
		{"err", state.StateErr},
	} {
		m, _ = boardKey(m, "j")
		if strings.Contains(m.View(), "Space seen") {
			t.Fatalf("did not expect Space seen hint on %s card:\n%s", tc.id, m.View())
		}
		m, _ = pressSpace(m)
		got, _ := store.Load(tc.id)
		if got.RawState != tc.wantState || got.SeenAfterComplete {
			t.Fatalf("Space mutated non-ready session %s: %+v", tc.id, got)
		}
	}
}

func TestSpaceOnConcurrentlyRemovedSessionReloadsWithoutError(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	doneAt := time.Now().Add(-time.Minute)
	if err := store.Save(state.Session{
		ID: "gone", Sector: "alpha", Agent: "claude", Title: "vanished",
		RawState: state.StateReady, CompletedAt: &doneAt,
	}); err != nil {
		t.Fatal(err)
	}
	m := tui.New(config.Config{
		Sectors: []config.Sector{{Name: "alpha", Path: t.TempDir()}},
	}, "", store)
	defer m.Close()
	um, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = um.(tui.Model)
	m, _ = boardKey(m, "enter")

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
