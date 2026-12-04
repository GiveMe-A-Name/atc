package hooks_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/qixuan/atc/internal/hooks"
	"github.com/qixuan/atc/internal/state"
)

type hookCard struct {
	t     *testing.T
	store *state.Store
	agent string
}

func newHookCard(t *testing.T, agent string) hookCard {
	t.Helper()
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(state.Session{ID: "card", Agent: agent, RawState: state.StateIdle}); err != nil {
		t.Fatal(err)
	}
	return hookCard{t, store, agent}
}

func (c hookCard) send(event, payload string) state.Session {
	c.t.Helper()
	if _, err := hooks.Handle(c.store, c.agent, event, "card", strings.NewReader(payload)); err != nil {
		c.t.Fatal(err)
	}
	s, err := c.store.Load("card")
	if err != nil {
		c.t.Fatal(err)
	}
	return s
}

func (c hookCard) unchanged(before state.Session, event, payload string) {
	c.t.Helper()
	if after := c.send(event, payload); !reflect.DeepEqual(after, before) {
		c.t.Fatalf("%s changed card:\nbefore %+v\nafter  %+v", event, before, after)
	}
}

func TestCodexRecapAndNewConversation(t *testing.T) {
	c := newHookCard(t, "codex")
	const turn1 = "01a23fb0-8b1c-7000-8000-000000000001"
	const turn2 = "01a23fb0-a4bf-7000-8000-000000000002"
	transcript := func(id, source string) string {
		path := filepath.Join(t.TempDir(), "rollout.jsonl")
		meta := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"source":"cli","thread_source":%q}}`, id, source)
		if err := os.WriteFile(path, []byte(meta+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	prompt := func(id, path, turn, title string) string {
		return fmt.Sprintf(`{"session_id":%q,"transcript_path":%q,"turn_id":%q,"prompt":%q}`, id, path, turn, title)
	}
	initial, err := c.store.Load("card")
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"UserPromptSubmit", "PreModelRequest", "Stop"} {
		c.unchanged(initial, event, `{"session_id":"auto-title","transcript_path":null,"prompt":"Generate a title"}`)
	}
	c.unchanged(initial, "Stop", `{"session_id":"recap","transcript_path":null,"last_assistant_message":"`+strings.Repeat("x", 1<<20)+`"}`)
	c.unchanged(initial, "Stop", `{"session_id":"recap"`)
	first := transcript("first", "user")
	s := c.send("UserPromptSubmit", prompt("first", first, turn1, "Run the project tests"))
	if s.AgentSessionID != "first" || s.RawState != "working" {
		t.Fatalf("first conversation: %+v", s)
	}
	for _, event := range []string{"UserPromptSubmit", "PreModelRequest", "PermissionRequest", "Stop"} {
		c.unchanged(s, event, `{"session_id":"recap","transcript_path":null,"last_assistant_message":"Summary","prompt":"Recap the turn"}`)
	}
	s = c.send("Stop", `{"session_id":"first","turn_id":"`+turn1+`","last_assistant_message":"All tests passed"}`)
	if s.RawState != "ready" || s.LastReply != "All tests passed" {
		t.Fatalf("result: %+v", s)
	}
	if _, err := c.store.Update("card", func(s *state.Session) { s.MarkSeen() }); err != nil {
		t.Fatal(err)
	}
	s, err = c.store.Load("card")
	if err != nil {
		t.Fatal(err)
	}
	c.unchanged(s, "Stop", `{"session_id":"recap","transcript_path":null,"last_assistant_message":"Summary"}`)
	c.unchanged(s, "UserPromptSubmit", prompt("feature", transcript("feature", "internal"), "other", "Generate title"))
	c.unchanged(s, "UserPromptSubmit", prompt("wrong", first, "other", "ID mismatch"))
	second := transcript("second", "user")
	c.unchanged(s, "SessionStart", fmt.Sprintf(`{"session_id":"second","transcript_path":%q}`, second))
	s = c.send("UserPromptSubmit", prompt("second", second, turn2, "Prepare the release"))
	if s.RawState != "working" || s.AgentSessionID != "second" || s.Title != "Prepare the release" || s.LastReply != "" || s.CompletedAt != nil {
		t.Fatalf("after /new: %+v", s)
	}
	for _, event := range []string{"PreModelRequest", "PermissionRequest", "Interrupt", "Stop"} {
		c.unchanged(s, event, fmt.Sprintf(`{"session_id":"first","transcript_path":%q,"turn_id":"`+turn1+`","last_assistant_message":"Old reply"}`, first))
	}
	c.unchanged(s, "UserPromptSubmit", prompt("first", first, turn1, "Run the project tests"))
	for _, extra := range []string{`"thread_id":"worker"`, `"agent_id":"worker"`} {
		c.unchanged(s, "PermissionRequest", `{"session_id":"second",`+extra+`}`)
	}
}

func TestCodexExecCanOwnANewCard(t *testing.T) {
	c := newHookCard(t, "codex")
	makePrompt := func(id string) string {
		path := filepath.Join(t.TempDir(), "rollout.jsonl")
		meta := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"source":"exec","thread_source":"user"}}`, id)
		if err := os.WriteFile(path, []byte(meta), 0600); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf(`{"session_id":%q,"transcript_path":%q,"prompt":"Run tests"}`, id, path)
	}
	s := c.send("UserPromptSubmit", makePrompt("root"))
	if s.RawState != "working" || s.AgentSessionID != "root" {
		t.Fatal(s)
	}
	c.unchanged(s, "UserPromptSubmit", makePrompt("nested"))
}

func TestCodexQuestionsApprovalsAndInterruptedTurn(t *testing.T) {
	c := newHookCard(t, "codex")
	for _, step := range []struct{ event, turn, extra, want string }{
		{"UserPromptSubmit", "one", "", "working"},
		{"PermissionRequest", "one", `,"tool_name":"Bash"`, "perm"},
		{"PostToolUse", "one", `,"tool_name":"Read"`, "perm"},
		{"PreModelRequest", "one", `,"kind":"sampling"`, "working"},
		{"PreToolUse", "one", `,"tool_name":"request_user_input","tool_input":{"questions":[{"question":"Which target?"}]}`, "ask"},
		{"PostToolUse", "one", `,"tool_name":"request_user_input"`, "working"},
		{"Interrupt", "one", "", "idle"},
		{"PreModelRequest", "one", `,"kind":"sampling"`, "idle"},
		{"Stop", "one", `,"last_assistant_message":"aborted"`, "idle"},
		{"UserPromptSubmit", "two", "", "working"},
		{"Stop", "one", "", "working"},
		{"Stop", "two", `,"last_assistant_message":"New result"`, "ready"},
	} {
		s := c.send(step.event, fmt.Sprintf(`{"session_id":"root","turn_id":%q%s}`, step.turn, step.extra))
		if s.RawState != step.want || (step.want == "ask" && s.Reason != "Which target?") || (s.CompletedAt != nil) != (step.want == "ready") {
			t.Fatalf("after %s (%s): %+v", step.event, step.turn, s)
		}
	}
}

func TestClaudeAndAgyOnlyAcceptTheirForegroundConversation(t *testing.T) {
	for _, agent := range []string{"claude", "agy"} {
		t.Run(agent, func(t *testing.T) {
			c := newHookCard(t, agent)
			opening, idField := "UserPromptSubmit", "session_id"
			if agent == "agy" {
				opening, idField = "SessionStart", "conversationId"
			}
			payload := func(id string) string { return fmt.Sprintf(`{%q:%q,"prompt":"Run release tests"}`, idField, id) }
			s := c.send(opening, payload("root"))
			if s.AgentSessionID != "root" {
				t.Fatal(s)
			}
			if agent == "agy" {
				if s.RawState != "idle" {
					t.Fatalf("SessionStart: %+v", s)
				}
				s = c.send("PreInvocation", payload("root"))
				c.unchanged(s, "PreInvocation", payload("child"))
			}
			if s.RawState != "working" {
				t.Fatal(s)
			}
			c.unchanged(s, "Stop", payload("child"))
			c.unchanged(s, "PermissionRequest", `{"session_id":"root","agent_id":"child"}`)
			foreign := c
			foreign.agent = "codex"
			foreign.unchanged(s, "UserPromptSubmit", `{"session_id":"root","prompt":"Wrong provider"}`)
			s = c.send("Stop", fmt.Sprintf(`{%q:"root","last_assistant_message":"Main result"}`, idField))
			if s.RawState != "ready" || s.LastReply != "Main result" || s.AgentSessionID != "root" {
				t.Fatal(s)
			}
		})
	}
}

func TestClaudeRootPermissionRetryAndFailure(t *testing.T) {
	c := newHookCard(t, "claude")
	for _, step := range []struct{ event, extra, want string }{
		{"UserPromptSubmit", "", "working"},
		{"PermissionRequest", `,"tool_name":"Bash"`, "perm"},
		{"PostToolUse", `,"tool_name":"Read"`, "perm"},
		{"PostToolBatch", "", "working"},
		{"PostToolUseFailure", `,"error":"Exit code 1","is_interrupt":false`, "working"},
		{"PostToolUseFailure", `,"error":"aborted","is_interrupt":true`, "idle"},
		{"UserPromptSubmit", "", "working"},
		{"StopFailure", `,"error":"rate_limit"`, "err"},
	} {
		s := c.send(step.event, `{"session_id":"root"`+step.extra+`}`)
		if s.RawState != step.want || (step.want == "err" && s.Reason != "rate limit") {
			t.Fatalf("%s: %+v", step.event, s)
		}
	}
}
