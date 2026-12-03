package hooks_test

import (
	"strings"
	"testing"
	"time"

	"github.com/qixuan/atc/internal/hooks"
	"github.com/qixuan/atc/internal/state"
)

func TestHandleLifecycleAndAutoTitle(t *testing.T) {
	// Isolate from any live ATC zmx session running on the developer machine.
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("ATC_SESSION_ID", "")

	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	now := time.Now()
	sess := state.Session{
		ID:        "sess1",
		Sector:    "alpha",
		Agent:     "claude",
		Title:     "",
		RawState:  state.StateIdle,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := store.Save(sess); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// 1. UserPromptSubmit populates auto-title from the prompt and transitions to working.
	_, err = hooks.Handle(store, "claude", "UserPromptSubmit", "sess1", strings.NewReader(`{"prompt":"Fix OAuth token refresh flow"}`))
	if err != nil {
		t.Fatalf("Handle UserPromptSubmit: %v", err)
	}
	got, _ := store.Load("sess1")
	if got.Title != "Fix OAuth token refresh flow" || got.RawState != state.StateWorking {
		t.Fatalf("after UserPromptSubmit: title=%q state=%q", got.Title, got.RawState)
	}

	// 2. PermissionRequest switches to perm without letting notification/error messages overwrite title.
	_, err = hooks.Handle(store, "claude", "PermissionRequest", "sess1", strings.NewReader(`{"message":"Allow running bash command?"}`))
	if err != nil {
		t.Fatalf("Handle PermissionRequest: %v", err)
	}
	got, _ = store.Load("sess1")
	if got.RawState != state.StatePerm || got.Reason != "permission" || got.Title != "Fix OAuth token refresh flow" {
		t.Fatalf("after PermissionRequest: %+v", got)
	}

	// 3. Stop marks ready with CompletedAt, preserving existing title.
	_, err = hooks.Handle(store, "claude", "Stop", "sess1", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("Handle Stop: %v", err)
	}
	got, _ = store.Load("sess1")
	if got.RawState != state.StateReady || got.CompletedAt == nil || got.Title != "Fix OAuth token refresh flow" {
		t.Fatalf("after Stop: %+v", got)
	}

	// 4. AGY hook always returns valid pass-through JSON even for standalone sessions.
	res, err := hooks.Handle(store, "agy", "Stop", "", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("Handle agy standalone: %v", err)
	}
	if !strings.Contains(res.Stdout, `"decision"`) {
		t.Fatalf("expected agy JSON stdout, got %q", res.Stdout)
	}

	// 5. AGY Stop with network error transitions to StateErr.
	_, err = hooks.Handle(store, "agy", "Stop", "sess1", strings.NewReader(`{"terminationReason":"ERROR","error":"ECONNRESET fetch failed"}`))
	if err != nil {
		t.Fatalf("Handle agy error stop: %v", err)
	}
	got, _ = store.Load("sess1")
	if got.RawState != state.StateErr || got.Reason != "network" {
		t.Fatalf("expected err/network, got %+v", got)
	}

	// 6. Explicit Rename locks the title against future auto-title updates.
	if err := hooks.Rename(store, "sess1", "manual-title"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	got, _ = store.Load("sess1")
	if got.Title != "manual-title" || !got.TitleLocked {
		t.Fatalf("expected locked manual-title, got title=%q locked=%v", got.Title, got.TitleLocked)
	}

	// 7. ATC_SESSION_ID env fallback resolves session when --session flag is omitted.
	t.Setenv("ATC_SESSION_ID", "sess1")
	_, err = hooks.Handle(store, "codex", "UserPromptSubmit", "", strings.NewReader(`{"prompt":"check codex working"}`))
	if err != nil {
		t.Fatalf("Handle codex env fallback: %v", err)
	}
	got, _ = store.Load("sess1")
	if got.RawState != state.StateWorking || got.Title != "manual-title" {
		t.Fatalf("expected working with locked title preserved, got state=%q title=%q", got.RawState, got.Title)
	}
}

func TestLatestSubstantivePromptTitle(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("ATC_SESSION_ID", "")

	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	now := time.Now()
	if err := store.Save(state.Session{
		ID:        "sess-title",
		Sector:    "alpha",
		Agent:     "claude",
		RawState:  state.StateIdle,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	steps := []struct {
		name      string
		agent     string
		event     string
		payload   string
		wantTitle string
	}{
		{
			name:      "initial non-substantive filler leaves title empty",
			agent:     "claude",
			event:     "UserPromptSubmit",
			payload:   `{"prompt":"你好"}`,
			wantTitle: "",
		},
		{
			name:      "substantive Chinese prompt under 40 runes is kept intact",
			agent:     "claude",
			event:     "UserPromptSubmit",
			payload:   `{"prompt":"修复登录超时问题"}`,
			wantTitle: "修复登录超时问题",
		},
		{
			name:      "short follow-up nudge preserves previous title",
			agent:     "claude",
			event:     "UserPromptSubmit",
			payload:   `{"prompt":"继续吧"}`,
			wantTitle: "修复登录超时问题",
		},
		{
			name:      "bare slash command preserves previous title",
			agent:     "claude",
			event:     "UserPromptSubmit",
			payload:   `{"prompt":"/compact"}`,
			wantTitle: "修复登录超时问题",
		},
		{
			name:      "option choice preserves previous title",
			agent:     "claude",
			event:     "UserPromptSubmit",
			payload:   `{"prompt":"选 2"}`,
			wantTitle: "修复登录超时问题",
		},
		{
			name:      "prompt over 40 runes truncates to 40 runes plus ellipsis",
			agent:     "agy",
			event:     "PreInvocation",
			payload:   `{"lastUserInput":"我觉得目前的 session 标题方式不太直观，想改成显示最近一条有实质内容的 prompt"}`,
			wantTitle: "我觉得目前的 session 标题方式不太直观，想改成显示最近一条有实质内容的...",
		},
		{
			name:      "slash command with substantive body strips command prefix",
			agent:     "codex",
			event:     "UserPromptSubmit",
			payload:   `{"prompt":"/plan 重构 session 标题展示"}`,
			wantTitle: "重构 session 标题展示",
		},
		{
			name:      "exactly 40 runes has no ellipsis",
			agent:     "claude",
			event:     "UserPromptSubmit",
			payload:   `{"prompt":"一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十"}`,
			wantTitle: "一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十",
		},
		{
			name:      "multiline prompt skips code fence",
			agent:     "claude",
			event:     "UserPromptSubmit",
			payload:   `{"prompt":"排查 zmx 僵尸 socket\n` + "```" + `sh\nzmx list\n` + "```" + `"}`,
			wantTitle: "排查 zmx 僵尸 socket",
		},
	}

	for _, tc := range steps {
		if _, err := hooks.Handle(store, tc.agent, tc.event, "sess-title", strings.NewReader(tc.payload)); err != nil {
			t.Fatalf("%s: Handle: %v", tc.name, err)
		}
		got, err := store.Load("sess-title")
		if err != nil {
			t.Fatalf("%s: Load: %v", tc.name, err)
		}
		if got.Title != tc.wantTitle {
			t.Fatalf("%s: title=%q, want %q", tc.name, got.Title, tc.wantTitle)
		}
	}
}

func TestCodexGoalTurnsWithoutPromptSubmit(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(state.Session{ID: "goal", Agent: "codex", RawState: state.StateIdle}); err != nil {
		t.Fatal(err)
	}

	const sampling = `{"kind":"sampling","thread_id":"root","session_id":"root"}`
	for _, step := range []struct{ event, payload, want string }{
		{"PreModelRequest", `{"kind":"foreground_compaction"}`, state.StateIdle},
		{"PreModelRequest", sampling, state.StateWorking},
		{"Stop", `{}`, state.StateReady},
		{"PreModelRequest", sampling, state.StateWorking},
		{"Stop", `{}`, state.StateReady},
	} {
		if _, err := hooks.Handle(store, "codex", step.event, "goal", strings.NewReader(step.payload)); err != nil {
			t.Fatal(err)
		}
		got, err := store.Load("goal")
		if err != nil {
			t.Fatal(err)
		}
		if got.RawState != step.want {
			t.Fatalf("after %s %s: got %s, want %s", step.event, step.payload, got.RawState, step.want)
		}
	}
}

func TestHooksDistinguishForegroundWorkFromBackgroundEvents(t *testing.T) {
	for _, tc := range []struct {
		name, agent, event, payload, want string
	}{
		{"codex child agent", "codex", "PreModelRequest", `{"agent_id":"worker","kind":"sampling"}`, state.StateReady},
		{"codex child thread", "codex", "PreModelRequest", `{"thread_id":"child","session_id":"root","kind":"sampling"}`, state.StateReady},
		{"codex background compaction", "codex", "PreModelRequest", `{"kind":"background_compaction"}`, state.StateReady},
		{"codex late tool result", "codex", "PostToolUse", `{"tool_name":"Bash"}`, state.StateReady},
		{"claude subagent", "claude", "PreToolUse", `{"agent_id":"child","tool_name":"Read"}`, state.StateReady},
		{"claude running task", "claude", "Stop", `{"background_tasks":[{"type":"shell","status":"running"}]}`, state.StateWorking},
		{"claude scheduled wakeup", "claude", "Stop", `{"background_tasks":[],"session_crons":[{"recurring":true}]}`, state.StateReady},
		{"claude failed with a running task", "claude", "Stop", `{"error":"timeout","background_tasks":[{"status":"running"}]}`, state.StateErr},
		{"agy late tool result", "agy", "PostToolUse", `{"toolCall":{"name":"run_command"}}`, state.StateReady},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := state.NewStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			if err := store.Save(state.Session{ID: "s1", Agent: tc.agent, RawState: state.StateReady, CompletedAt: &start}); err != nil {
				t.Fatal(err)
			}
			if _, err := hooks.Handle(store, tc.agent, tc.event, "s1", strings.NewReader(tc.payload)); err != nil {
				t.Fatal(err)
			}
			got, err := store.Load("s1")
			if err != nil {
				t.Fatal(err)
			}
			if got.RawState != tc.want || (tc.want != state.StateReady && (got.CompletedAt != nil || got.SeenAfterComplete)) {
				t.Fatalf("after %s: state=%s completed=%v seen=%v, want %s", tc.event, got.RawState, got.CompletedAt, got.SeenAfterComplete, tc.want)
			}
		})
	}
}

func TestBlockingTransitionsClearCompletionMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, agent, event, payload, wantState, wantReason string
	}{
		{"permission clears completion", "claude", "PermissionRequest", `{}`, state.StatePerm, "permission"},
		{"ask clears completion", "agy", "PreToolUse", `{"toolCall":{"name":"ask_question"}}`, state.StateAsk, "confirm"},
		{"error clears completion", "codex", "Stop", `{"error":"HTTP 429 rate limit"}`, state.StateErr, "rate limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := state.NewStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			doneAt := time.Now().Add(-time.Minute)
			if err := store.Save(state.Session{
				ID:                "s1",
				Agent:             tc.agent,
				RawState:          state.StateReady,
				CompletedAt:       &doneAt,
				SeenAfterComplete: true,
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := hooks.Handle(store, tc.agent, tc.event, "s1", strings.NewReader(tc.payload)); err != nil {
				t.Fatal(err)
			}
			got, err := store.Load("s1")
			if err != nil {
				t.Fatal(err)
			}
			if got.RawState != tc.wantState || got.Reason != tc.wantReason || got.CompletedAt != nil || got.SeenAfterComplete {
				t.Fatalf("after %s: got %+v, want state=%s reason=%q with cleared completion metadata", tc.event, got, tc.wantState, tc.wantReason)
			}
		})
	}
}
