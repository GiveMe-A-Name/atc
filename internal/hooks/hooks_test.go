package hooks_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
		CreatedAt: now,
		UpdatedAt: now,
	}
	sess.SetIdle()
	if err := store.Save(sess); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// 1. UserPromptSubmit populates auto-title from the prompt and transitions to working.
	_, err = hooks.Handle(store, "claude", "UserPromptSubmit", "sess1", strings.NewReader(`{"prompt":"Fix OAuth token refresh flow"}`))
	if err != nil {
		t.Fatalf("Handle UserPromptSubmit: %v", err)
	}
	got, _ := store.Load("sess1")
	if got.Title != "Fix OAuth token refresh flow" || got.Status().RawState != state.StateWorking {
		t.Fatalf("after UserPromptSubmit: title=%q state=%q", got.Title, got.Status().RawState)
	}

	// 2. PermissionRequest switches to perm without letting notification/error messages overwrite title.
	_, err = hooks.Handle(store, "claude", "PermissionRequest", "sess1", strings.NewReader(`{"message":"Allow running bash command?"}`))
	if err != nil {
		t.Fatalf("Handle PermissionRequest: %v", err)
	}
	got, _ = store.Load("sess1")
	if got.Status().RawState != state.StatePerm || got.Status().Reason != "permission" || got.Title != "Fix OAuth token refresh flow" {
		t.Fatalf("after PermissionRequest: %+v", got)
	}

	// 3. Stop marks ready with CompletedAt, preserving existing title.
	_, err = hooks.Handle(store, "claude", "Stop", "sess1", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("Handle Stop: %v", err)
	}
	got, _ = store.Load("sess1")
	if got.Status().RawState != state.StateReady || got.Status().CompletedAt == nil || got.Title != "Fix OAuth token refresh flow" {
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
	if got.Status().RawState != state.StateErr || got.Status().Reason != "network" {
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
	if got.Status().RawState != state.StateWorking || got.Title != "manual-title" {
		t.Fatalf("expected working with locked title preserved, got state=%q title=%q", got.Status().RawState, got.Title)
	}
}

func TestRenamePreservesExistingSessionStatusOnDisk(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, fields := range []map[string]any{
		{"raw_state": "ready", "completed_at": "2025-01-02T03:04:05Z", "seen_after_complete": true, "last_reply": "Previous reply"},
		{"raw_state": "err", "reason": "network"},
	} {
		fields["id"] = "legacy"
		data, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(store.Path("legacy"), data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := hooks.Rename(store, "legacy", "Renamed task"); err != nil {
			t.Fatal(err)
		}
		data, err = os.ReadFile(store.Path("legacy"))
		if err != nil {
			t.Fatal(err)
		}
		var record map[string]any
		if err := json.Unmarshal(data, &record); err != nil {
			t.Fatal(err)
		}
		fields["title"] = "Renamed task"
		for k, want := range fields {
			if record[k] != want {
				t.Errorf("on-disk %s after rename: got %v, want %v", k, record[k], want)
			}
		}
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
	session := state.Session{
		ID:        "sess-title",
		Sector:    "alpha",
		Agent:     "claude",
		CreatedAt: now,
		UpdatedAt: now,
	}
	session.SetIdle()
	if err := store.Save(session); err != nil {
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
	session := state.Session{ID: "goal", Agent: "codex"}
	session.SetIdle()
	if err := store.Save(session); err != nil {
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
		if got.Status().RawState != step.want {
			t.Fatalf("after %s %s: got %s, want %s", step.event, step.payload, got.Status().RawState, step.want)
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
		{"claude idle reminder after completion", "claude", "Notification", `{"notification_type":"idle_prompt","message":"Claude is waiting for your input"}`, state.StateReady},
		{"claude untyped notification", "claude", "Notification", `{"message":"Waiting for input"}`, state.StateReady},
		{"message alone cannot declare a dialog", "claude", "Notification", `{"message":"elicitation_dialog"}`, state.StateReady},
		{"incidental error text is not an error event", "claude", "Notification", `{"message":"No errors. Waiting for your input."}`, state.StateReady},
		{"incidental permission text is not an approval request", "claude", "Notification", `{"message":"No permission needed."}`, state.StateReady},
		{"claude informational notification", "claude", "Notification", `{"notification_type":"auth_success"}`, state.StateReady},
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
			session := state.Session{ID: "s1", Agent: tc.agent}
			session.SetReady(start)
			if err := store.Save(session); err != nil {
				t.Fatal(err)
			}
			if _, err := hooks.Handle(store, tc.agent, tc.event, "s1", strings.NewReader(tc.payload)); err != nil {
				t.Fatal(err)
			}
			got, err := store.Load("s1")
			if err != nil {
				t.Fatal(err)
			}
			if got.Status().RawState != tc.want || (tc.want != state.StateReady && (got.Status().CompletedAt != nil || got.Status().SeenAfterComplete)) {
				t.Fatalf("after %s: state=%s completed=%v seen=%v, want %s", tc.event, got.Status().RawState, got.Status().CompletedAt, got.Status().SeenAfterComplete, tc.want)
			}
		})
	}
}

func TestBlockingTransitionsClearCompletionMetadata(t *testing.T) {
	for _, tc := range []struct {
		name, agent, event, payload, wantState, wantReason string
	}{
		{"permission clears completion", "claude", "PermissionRequest", `{}`, state.StatePerm, "permission"},
		{"claude permission prompt", "claude", "Notification", `{"notification_type":"permission_prompt"}`, state.StatePerm, "permission"},
		{"claude elicitation dialog", "claude", "Notification", `{"notification_type":"elicitation_dialog"}`, state.StateAsk, "confirm"},
		{"ask clears completion", "agy", "PreToolUse", `{"toolCall":{"name":"ask_question"}}`, state.StateAsk, "confirm"},
		{"error clears completion", "codex", "Stop", `{"error":"HTTP 429 rate limit"}`, state.StateErr, "rate limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := state.NewStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			doneAt := time.Now().Add(-time.Minute)
			session := state.Session{
				ID:    "s1",
				Agent: tc.agent,
			}
			session.SetReady(doneAt)
			session.SetLastReply("previous reply")
			session.MarkSeen()
			if err := store.Save(session); err != nil {
				t.Fatal(err)
			}
			if _, err := hooks.Handle(store, tc.agent, tc.event, "s1", strings.NewReader(tc.payload)); err != nil {
				t.Fatal(err)
			}
			got, err := store.Load("s1")
			if err != nil {
				t.Fatal(err)
			}
			if got.Status().RawState != tc.wantState || got.Status().Reason != tc.wantReason || got.Status().CompletedAt != nil || got.Status().SeenAfterComplete || got.Status().LastReply != "" {
				t.Fatalf("after %s: got %+v, want state=%s reason=%q with cleared completion metadata", tc.event, got, tc.wantState, tc.wantReason)
			}
		})
	}
}

func TestStopCapturesLastReplySummary(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("ATC_SESSION_ID", "")

	t.Run("direct payload markdown cleanup and clearing on next turn", func(t *testing.T) {
		store, err := state.NewStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		session := state.Session{ID: "s1", Agent: "claude", Title: "Ship PR #2"}
		session.SetWorking()
		if err := store.Save(session); err != nil {
			t.Fatal(err)
		}
		payload := `{"last_assistant_message":"## Summary\n\n- Pushed ` + "`shell`" + ` in [PR #2](https://github.com/org/repo/pull/2).\n- **Tests** pass.\n` + "```sh\\ngo test ./...\\n```" + `"}`
		if _, err := hooks.Handle(store, "claude", "Stop", "s1", strings.NewReader(payload)); err != nil {
			t.Fatal(err)
		}
		got, err := store.Load("s1")
		if err != nil {
			t.Fatal(err)
		}
		want := "Pushed shell in PR #2. Tests pass."
		if got.Status().RawState != state.StateReady || got.Title != "Ship PR #2" || got.Status().LastReply != want {
			t.Fatalf("after Stop: state=%s title=%q reply=%q, want reply=%q", got.Status().RawState, got.Title, got.Status().LastReply, want)
		}

		// Starting a new turn clears the previous turn's reply summary.
		if _, err := hooks.Handle(store, "claude", "UserPromptSubmit", "s1", strings.NewReader(`{"prompt":"Refactor config loader"}`)); err != nil {
			t.Fatal(err)
		}
		got, _ = store.Load("s1")
		if got.Status().RawState != state.StateWorking || got.Status().LastReply != "" {
			t.Fatalf("expected working turn to clear LastReply, got state=%s reply=%q", got.Status().RawState, got.Status().LastReply)
		}
	})

	t.Run("agy Stop reads latest assistant response from transcriptPath", func(t *testing.T) {
		store, err := state.NewStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		session := state.Session{ID: "agy1", Agent: "agy", Title: "提交代码并提 PR"}
		session.SetWorking()
		if err := store.Save(session); err != nil {
			t.Fatal(err)
		}
		transcript := filepath.Join(t.TempDir(), "transcript.jsonl")
		lines := []string{
			`{"type":"USER_INPUT","source":"USER_EXPLICIT","content":"旧问题"}`,
			`{"type":"PLANNER_RESPONSE","source":"MODEL","content":"旧回复"}`,
			`{"type":"USER_INPUT","source":"USER_EXPLICIT","content":"提交并提 PR"}`,
			`{"type":"PLANNER_RESPONSE","source":"MODEL","tool_calls":[{"name":"run_command"}]}`,
			`{"type":"GENERIC","source":"MODEL","content":"tool output"}`,
			`{"type":"PLANNER_RESPONSE","source":"MODEL","content":"## 总结\n\n已完成提交并创建 PR #2"}`,
		}
		if err := os.WriteFile(transcript, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		payload := fmt.Sprintf(`{"terminationReason":"NO_TOOL_CALL","fullyIdle":true,"transcriptPath":%q}`, transcript)
		if _, err := hooks.Handle(store, "agy", "Stop", "agy1", strings.NewReader(payload)); err != nil {
			t.Fatal(err)
		}
		got, _ := store.Load("agy1")
		want := "已完成提交并创建 PR #2"
		if got.Status().RawState != state.StateReady || got.Status().LastReply != want {
			t.Fatalf("after agy Stop: state=%s reply=%q, want %q", got.Status().RawState, got.Status().LastReply, want)
		}
	})

	t.Run("reply summary caps at 40 runes matching title length", func(t *testing.T) {
		store, err := state.NewStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		session := state.Session{ID: "s1", Agent: "claude"}
		session.SetWorking()
		if err := store.Save(session); err != nil {
			t.Fatal(err)
		}
		exact40 := "一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十"
		if _, err := hooks.Handle(store, "claude", "Stop", "s1", strings.NewReader(fmt.Sprintf(`{"last_assistant_message":%q}`, exact40))); err != nil {
			t.Fatal(err)
		}
		got, _ := store.Load("s1")
		if got.Status().LastReply != exact40 {
			t.Fatalf("expected 40-rune reply kept intact, got %q", got.Status().LastReply)
		}

		over40 := exact40 + "超出部分"
		if _, err := hooks.Handle(store, "claude", "Stop", "s1", strings.NewReader(fmt.Sprintf(`{"last_assistant_message":%q}`, over40))); err != nil {
			t.Fatal(err)
		}
		got, _ = store.Load("s1")
		want := exact40 + "..."
		if got.Status().LastReply != want {
			t.Fatalf("expected >40-rune reply truncated to 40 runes + ellipsis, got %q, want %q", got.Status().LastReply, want)
		}
	})

	t.Run("transcript scan stops at user turn boundary", func(t *testing.T) {
		for _, tc := range []struct {
			name, agent, field string
			lines              []string
		}{
			{
				name:  "agy USER_INPUT boundary",
				agent: "agy",
				field: "transcriptPath",
				lines: []string{
					`{"type":"PLANNER_RESPONSE","source":"MODEL","content":"previous turn reply"}`,
					`{"type":"USER_INPUT","source":"USER_EXPLICIT","content":"new turn with no reply text"}`,
					`{"type":"PLANNER_RESPONSE","source":"MODEL","tool_calls":[{"name":"run_command"}]}`,
				},
			},
			{
				name:  "codex response_item input_text boundary",
				agent: "codex",
				field: "transcript_path",
				lines: []string{
					`{"type":"response_item","payload":{"role":"assistant","content":[{"type":"output_text","text":"older codex reply"}]}}`,
					`{"type":"response_item","payload":{"role":"user","content":[{"type":"input_text","text":"run build only"}]}}`,
					`{"type":"response_item","payload":{"type":"function_call_output","output":"ok"}}`,
				},
			},
			{
				name:  "claude user text boundary after tool_result",
				agent: "claude",
				field: "transcript_path",
				lines: []string{
					`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"older claude reply"}]}}`,
					`{"type":"user","message":{"role":"user","content":"run script only"}}`,
					`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash"}]}}`,
					`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"ok"}]}}`,
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				store, err := state.NewStore(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				session := state.Session{ID: "s1", Agent: tc.agent}
				session.SetWorking()
				if err := store.Save(session); err != nil {
					t.Fatal(err)
				}
				transcript := filepath.Join(t.TempDir(), "transcript.jsonl")
				if err := os.WriteFile(transcript, []byte(strings.Join(tc.lines, "\n")+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				payload := fmt.Sprintf(`{%q:%q}`, tc.field, transcript)
				if _, err := hooks.Handle(store, tc.agent, "Stop", "s1", strings.NewReader(payload)); err != nil {
					t.Fatal(err)
				}
				got, _ := store.Load("s1")
				if got.Status().LastReply != "" {
					t.Fatalf("expected empty LastReply when latest turn has no assistant text, got %q", got.Status().LastReply)
				}
			})
		}
	})

	t.Run("strips ANSI escapes, falls back on empty direct summary, and tails large transcripts", func(t *testing.T) {
		store, err := state.NewStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		session := state.Session{ID: "s1", Agent: "agy"}
		session.SetWorking()
		if err := store.Save(session); err != nil {
			t.Fatal(err)
		}
		// Direct camelCase payload with ANSI sequences and control chars.
		if _, err := hooks.Handle(store, "agy", "Stop", "s1", strings.NewReader(
			`{"lastAssistantMessage":"\u001b[32mOK\u001b[0m\u0007 build passed"}`,
		)); err != nil {
			t.Fatal(err)
		}
		got, _ := store.Load("s1")
		if got.Status().LastReply != "OK build passed" {
			t.Fatalf("expected ANSI and control chars stripped, got %q", got.Status().LastReply)
		}

		// Formatting-only direct field falls back to a >256 KiB transcript's tail.
		transcript := filepath.Join(t.TempDir(), "large.jsonl")
		padding := strings.Repeat("x", 300*1024)
		body := fmt.Sprintf(
			"{\"type\":\"PLANNER_RESPONSE\",\"source\":\"MODEL\",\"content\":\"%s\"}\n{\"type\":\"USER_INPUT\",\"source\":\"USER_EXPLICIT\",\"content\":\"check\"}\n{\"type\":\"PLANNER_RESPONSE\",\"source\":\"MODEL\",\"content\":\"Tail reply after 300KB\"}\n",
			padding,
		)
		if err := os.WriteFile(transcript, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		payload := fmt.Sprintf(`{"lastAssistantMessage":"---","transcriptPath":%q}`, transcript)
		if _, err := hooks.Handle(store, "agy", "Stop", "s1", strings.NewReader(payload)); err != nil {
			t.Fatal(err)
		}
		got, _ = store.Load("s1")
		if got.Status().LastReply != "Tail reply after 300KB" {
			t.Fatalf("expected fallback to large transcript tail, got %q", got.Status().LastReply)
		}
	})

	t.Run("claude and codex transcripts extract latest assistant text", func(t *testing.T) {
		for _, tc := range []struct {
			name, agent string
			lines       []string
			want        string
		}{
			{
				name:  "claude transcript",
				agent: "claude",
				lines: []string{
					`{"type":"user","message":{"role":"user","content":"run tests"}}`,
					`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash"}]}}`,
					`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"ok"}]}}`,
					`{"type":"assistant","message":{"role":"assistant","content":[{"type":"thinking","thinking":"..."},{"type":"text","text":"All 42 tests passed."}]}}`,
				},
				want: "All 42 tests passed.",
			},
			{
				name:  "codex event_msg transcript",
				agent: "codex",
				lines: []string{
					`{"type":"event_msg","payload":{"type":"user_message","message":"push branch"}}`,
					`{"type":"event_msg","payload":{"type":"agent_message","message":"Pushed feat/foo to origin."}}`,
				},
				want: "Pushed feat/foo to origin.",
			},
			{
				name:  "codex response_item transcript",
				agent: "codex",
				lines: []string{
					`{"type":"response_item","payload":{"role":"user","content":[{"type":"input_text","text":"check diff"}]}}`,
					`{"type":"response_item","payload":{"role":"assistant","content":[{"type":"output_text","text":"No uncommitted changes left."}]}}`,
				},
				want: "No uncommitted changes left.",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				store, err := state.NewStore(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				session := state.Session{ID: "s1", Agent: tc.agent}
				session.SetWorking()
				if err := store.Save(session); err != nil {
					t.Fatal(err)
				}
				transcript := filepath.Join(t.TempDir(), "transcript.jsonl")
				if err := os.WriteFile(transcript, []byte(strings.Join(tc.lines, "\n")+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				payload := fmt.Sprintf(`{"transcript_path":%q}`, transcript)
				if _, err := hooks.Handle(store, tc.agent, "Stop", "s1", strings.NewReader(payload)); err != nil {
					t.Fatal(err)
				}
				got, _ := store.Load("s1")
				if got.Status().LastReply != tc.want {
					t.Fatalf("got LastReply=%q, want %q", got.Status().LastReply, tc.want)
				}
			})
		}
	})
}

func TestCaptureAgentSessionIDAndCleanExit(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("ATC_SESSION_ID", "")

	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, agent, event, payload, wantID string
	}{
		{"claude session_id", "claude", "UserPromptSubmit", `{"prompt":"work","session_id":"claude-uuid-1"}`, "claude-uuid-1"},
		{"codex session_id", "codex", "UserPromptSubmit", `{"prompt":"work","session_id":"codex-uuid-1"}`, "codex-uuid-1"},
		{"agy conversationId", "agy", "PreInvocation", `{"prompt":"work","conversationId":"agy-conv-1"}`, "agy-conv-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := "sess-" + tc.agent
			session := state.Session{ID: id, Agent: tc.agent}
			session.SetIdle()
			if err := store.Save(session); err != nil {
				t.Fatal(err)
			}
			if _, err := hooks.Handle(store, tc.agent, tc.event, id, strings.NewReader(tc.payload)); err != nil {
				t.Fatal(err)
			}
			got, err := store.Load(id)
			if err != nil {
				t.Fatal(err)
			}
			if got.AgentSessionID != tc.wantID {
				t.Fatalf("got AgentSessionID=%q, want %q", got.AgentSessionID, tc.wantID)
			}
		})
	}

	// Subsequent prompts update AgentSessionID (e.g. after /clear or /resume), while
	// subagent events and invalid whitespace IDs never overwrite the root session ID.
	if _, err := hooks.Handle(store, "claude", "UserPromptSubmit", "sess-claude", strings.NewReader(`{"prompt":"fresh","session_id":"claude-uuid-2"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := hooks.Handle(store, "claude", "Stop", "sess-claude", strings.NewReader(`{"agent_id":"sub-1","session_id":"sub-uuid"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := hooks.Handle(store, "claude", "Stop", "sess-claude", strings.NewReader(`{"session_id":"bad id with space"}`)); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load("sess-claude")
	if err != nil {
		t.Fatal(err)
	}
	if got.AgentSessionID != "claude-uuid-2" {
		t.Fatalf("expected latest valid root AgentSessionID, got %q", got.AgentSessionID)
	}

	// Clean exit hook deletes the session record immediately.
	res, err := hooks.Handle(store, "agy", "exit", "sess-agy", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Stdout != "{}" {
		t.Fatalf("expected agy pass-through JSON on exit, got %q", res.Stdout)
	}
	if _, err := store.Load("sess-agy"); !os.IsNotExist(err) {
		t.Fatalf("expected sess-agy removed after exit hook, got err=%v", err)
	}
}
