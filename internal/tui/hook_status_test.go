package tui_test

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/qixuan/atc/internal/config"
	"github.com/qixuan/atc/internal/hooks"
	"github.com/qixuan/atc/internal/state"
	"github.com/qixuan/atc/internal/tui"
)

func TestBoardUsesHookStatusWhenTerminalContainsOldErrors(t *testing.T) {
	if _, err := exec.LookPath("zmx"); err != nil {
		t.Skip("requires zmx")
	}
	// A short, private namespace also fits macOS Unix socket paths.
	root, err := os.MkdirTemp("/tmp", "atc-status-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	t.Setenv("XDG_STATE_HOME", root)
	t.Setenv("ZMX_DIR", filepath.Join(config.StateDir(), "sockets"))
	t.Setenv("ZMX_SESSION", "")
	t.Setenv("ZMX_SESSION_PREFIX", "")
	t.Setenv("SHELL", "/bin/sh")
	store, err := state.NewStore(config.StateDir())
	if err != nil {
		t.Fatal(err)
	}
	emit := func(agent, event, payload string) {
		t.Helper()
		if _, err := hooks.Handle(store, agent, event, agent, strings.NewReader(payload)); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Config{Sectors: []config.Sector{{Name: "alpha"}}}
	agents := []string{"agy", "codex", "claude"}
	zmx := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "zmx", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("zmx %s: %v (%s)", args[0], err, out)
		}
		return string(out)
	}
	for _, agent := range agents {
		name := "atc-" + agent
		zmx("run", name, "-d", "/bin/sh", "-c", "echo HTTP 429 rate limit exceeded and permission required; exec sleep 90")
		t.Cleanup(func() { zmx("kill", name) })
		deadline := time.Now().Add(3 * time.Second)
		for !strings.Contains(zmx("history", name, "--screen"), "429") {
			if time.Now().After(deadline) {
				t.Fatalf("missing rate-limit text in test terminal %s", agent)
			}
			time.Sleep(20 * time.Millisecond)
		}
		if err := store.Save(state.Session{ID: agent, Agent: agent, Sector: "alpha", CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		emit(agent, "Stop", `{"terminationReason":"ERROR","error":"HTTP 429 Too Many Requests"}`)
	}
	// This vanished session tells us the board has polled zmx at least once.
	if err := store.Save(state.Session{ID: "vanished", Sector: "alpha", CreatedAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	board := tui.New(cfg, "", store)
	defer board.Close()
	if view := board.View(); strings.Count(view, "· rate limit") != 3 {
		t.Fatalf("expected hook-reported errors on all cards:\n%s", view)
	}
	emit("agy", "PreInvocation", `{"lastUserInput":"resume"}`)
	emit("codex", "UserPromptSubmit", `{"prompt":"try again"}`)
	if s, err := store.Load("codex"); err != nil || s.Status().RawState != state.StateWorking || s.Status().Reason != "" {
		t.Fatalf("expected the Codex prompt hook to clear its old error, got %+v (%v)", s, err)
	}
	emit("codex", "Stop", `{}`)
	updated, _ := board.Update(tui.AttachDoneMsg{SessionID: "codex"})
	board = updated.(tui.Model)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	stopAfterPoll := tea.WithFilter(func(_ tea.Model, msg tea.Msg) tea.Msg {
		if _, err := os.Stat(store.Path("vanished")); os.IsNotExist(err) {
			return tea.Quit()
		}
		return msg
	})
	p := tea.NewProgram(board, tea.WithContext(ctx), tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutRenderer(), tea.WithoutSignalHandler(), stopAfterPoll)
	final, err := p.Run()
	if err != nil {
		t.Fatal(err)
	}
	view := final.View()
	if !strings.Contains(view, "– codex") || !strings.Contains(view, "× claude · rate limit") ||
		strings.Contains(view, "× agy") || strings.Contains(view, "? agy") {
		t.Errorf("terminal text overwrote hook status in the board:\n%s", view)
	}
	for agent, want := range map[string]string{"agy": state.StateWorking, "codex": state.StateIdle, "claude": state.StateErr} {
		session, err := store.Load(agent)
		if err != nil || session.EffectiveState() != want || (want != state.StateErr && session.Status().Reason != "") {
			t.Errorf("%s: want %s after reconciliation, got %s (%s), error %v", agent, want, session.Status().RawState, session.Status().Reason, err)
		}
	}
}

func TestClaudeCardDistinguishesQuestionsFromPermissions(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(state.Session{ID: "s1", Agent: "claude", Sector: "alpha", Title: "Release checklist"}); err != nil {
		t.Fatal(err)
	}
	board := tui.New(config.Config{Sectors: []config.Sector{{Name: "alpha"}}}, "", store)
	defer board.Close()
	const question = `{"tool_name":"AskUserQuestion","tool_input":{"questions":[{"header":"Target","question":"哪个\n环境？"},{"question":"何时发布？"}]}}`
	const ask = "! claude · ask · 哪个 环境？ · 何时发布？"
	const working = "⠋ claude"
	const perm = "? claude · permission"
	for _, step := range []struct{ event, payload, want string }{
		{"PreToolUse", question, ask},
		{"PermissionRequest", `{"tool_name":"AskUserQuestion"}`, ask},
		{"Notification", `{"notification_type":"permission_prompt"}`, ask},
		{"Notification", `{"notification_type":"elicitation_dialog","message":"Input needed"}`, ask},
		{"PostToolUse", `{"tool_name":"AskUserQuestion"}`, working},
		{"PermissionRequest", question, ask}, // the permission hook can carry the question itself
		{"PermissionRequest", `{"tool_name":"Bash"}`, perm},
		{"PostToolUse", `{"tool_name":"AskUserQuestion"}`, perm},
		{"PreToolUse", `{"tool_name":"AskUserQuestion","tool_input":{"questions":[]}}`, "! claude · ask"},
		{"PostToolUseFailure", `{"tool_name":"AskUserQuestion"}`, working},
		{"Notification", `{"notification_type":"permission_prompt"}`, perm},
		{"PermissionRequest", `{"tool_name":"AskUserQuestion","tool_input":{"questions":[{"question":"Keep __init__?"}]}}`, "! claude · ask · Keep __init__?"},
		{"Stop", `{"last_assistant_message":"Done"}`, "✓ claude · ready · Done"},
	} {
		if _, err := hooks.Handle(store, "claude", step.event, "s1", strings.NewReader(step.payload)); err != nil {
			t.Fatal(err)
		}
		updated, _ := board.Update(tui.SessionsChangedMsg{})
		board = updated.(tui.Model)
		view := board.View()
		if !strings.Contains(view, step.want) || !strings.Contains(view, "Release checklist") ||
			(step.want != ask && strings.Contains(view, "环境")) {
			t.Fatalf("after %s %s, want %q and unchanged title:\n%s", step.event, step.payload, step.want, view)
		}
	}
}

func TestInspectingACompletionCannotUndoANewPrompt(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	board := tui.New(config.Config{Sectors: []config.Sector{{Name: "alpha"}}}, "", store)
	defer board.Close()
	for range 16 {
		session := state.Session{ID: "codex", Agent: "codex", Sector: "alpha"}
		session.SetReady(time.Now())
		if err := store.Save(session); err != nil {
			t.Fatal(err)
		}
		reported := make(chan error, 1)
		go func() {
			_, err := hooks.Handle(store, "codex", "UserPromptSubmit", "codex", strings.NewReader(`{"prompt":"another turn"}`))
			reported <- err
		}()
		board.Update(tui.AttachDoneMsg{SessionID: "codex"})
		if err := <-reported; err != nil {
			t.Fatal(err)
		}
		s, err := store.Load("codex")
		if err != nil || s.Status().RawState != state.StateWorking || s.Status().SeenAfterComplete {
			t.Fatalf("inspection lost the prompt hook: %+v, %v", s, err)
		}
	}
}

func TestBoardShowsCodexManualCompactionStatus(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(state.Session{ID: "session", Agent: "codex", Sector: "alpha", AgentSessionID: "root"}); err != nil {
		t.Fatal(err)
	}
	board := tui.New(config.Config{Sectors: []config.Sector{{Name: "alpha"}}}, "", store)
	defer board.Close()
	for _, step := range []struct{ event, payload, want string }{
		{"PreCompact", `{"session_id":"root","turn_id":"one","trigger":"manual"}`, "⠋ codex"},
		{"PostCompact", `{"session_id":"root","turn_id":"one","trigger":"manual"}`, "✓ codex · ready"},
		{"PreCompact", `{"session_id":"root","turn_id":"two","trigger":"manual"}`, "⠋ codex"},
		{"Interrupt", `{"session_id":"root","turn_id":"two"}`, "– codex"},
	} {
		if _, err := hooks.Handle(store, "codex", step.event, "session", strings.NewReader(step.payload)); err != nil {
			t.Fatal(err)
		}
		model, _ := board.Update(tui.SessionsChangedMsg{})
		board = model.(tui.Model)
		if view := board.View(); !strings.Contains(view, step.want) {
			t.Fatalf("after %s, expected %q:\n%s", step.event, step.want, view)
		}
	}
}

func TestBoardShowsCompletionsImmediatelyAndClearsThemOnResume(t *testing.T) {
	for _, tc := range []struct {
		agent, event, payload string
	}{
		{"codex", "PreModelRequest", `{"kind":"sampling","thread_id":"root","session_id":"root"}`},
		{"claude", "PreToolUse", `{"tool_name":"Read","agent_type":"custom-main"}`},
		{"agy", "PreInvocation", `{"invocationNum":1}`},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			store, err := state.NewStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Save(state.Session{ID: "session", Agent: tc.agent, Sector: "alpha"}); err != nil {
				t.Fatal(err)
			}
			board := tui.New(config.Config{Sectors: []config.Sector{{Name: "alpha"}}}, "", store)
			defer board.Close()
			report := func(event, payload string) string {
				t.Helper()
				if _, err := hooks.Handle(store, tc.agent, event, "session", strings.NewReader(payload)); err != nil {
					t.Fatal(err)
				}
				model, _ := board.Update(tui.SessionsChangedMsg{})
				board = model.(tui.Model)
				return board.View()
			}
			view := report("Stop", `{}`)
			if !strings.Contains(view, "✓ "+tc.agent+" · ready") {
				t.Fatalf("expected completion before resuming:\n%s", view)
			}
			view = report(tc.event, tc.payload)
			if strings.Contains(view, "✓") || !strings.Contains(view, "⠋ "+tc.agent) {
				t.Fatalf("expected a working card and no completion on the map:\n%s", view)
			}
		})
	}
}
