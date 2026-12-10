package hooks_test

import (
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/qixuan/atc/internal/hooks"
	"github.com/qixuan/atc/internal/state"
)

const (
	agyStart = `{"conversationId":"root","invocationNum":0}`
	agyBusy  = `{"agent_state":"working","conversation_id":"root"}`
	agyIdle  = `{"agent_state":"idle","conversation_id":"root"}`
)

func (c hookCard) status(json string) state.Session {
	c.t.Helper()
	if err := hooks.ObserveAgyStatus(c.store, "card", strings.NewReader(json)); err != nil {
		c.t.Fatal(err)
	}
	s, err := c.store.Load("card")
	if err != nil {
		c.t.Fatal(err)
	}
	return s
}

func TestAgyInterruptedTurnReturnsToIdleWithoutAReply(t *testing.T) {
	c := newHookCard(t, "agy")
	c.send("PreInvocation", agyStart)
	c.status(agyBusy)
	for _, extra := range []string{`"task_count":1`, `"subagents":[{"name":"child","status":"running"}]`, `"pending_input_count":1`, `"tool_confirmation_pending":true`} {
		if got := c.status(strings.TrimSuffix(agyIdle, "}") + "," + extra + "}"); got.RawState != state.StateWorking {
			t.Fatalf("idle with %s cleared busy card: %+v", extra, got)
		}
	}
	got := c.status(`{"agent_state":"idle","conversation_id":"root","task_count":0,"subagents":[{"status":"completed"}]}`)
	if got.RawState != state.StateIdle || got.CompletedAt != nil || got.LastReply != "" || got.SeenAfterComplete {
		t.Fatalf("interrupted card: %+v", got)
	}
	if after := c.status(agyIdle); !reflect.DeepEqual(after, got) {
		t.Fatal("repeated idle snapshot rewrote the session")
	}
}

func TestAgyStatusDoesNotOverrideLifecycleHooks(t *testing.T) {
	for _, tc := range []struct{ name, event, payload string }{
		{"unread result", "Stop", `{"conversationId":"root","last_assistant_message":"All done","fullyIdle":true}`},
		{"question", "PreToolUse", `{"conversationId":"root","toolCall":{"name":"ask_question"}}`},
		{"permission", "perm", `{}`},
		{"error", "Stop", `{"conversationId":"root","terminationReason":"ERROR","error":"HTTP 429"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newHookCard(t, "agy")
			c.send("PreInvocation", agyStart)
			c.status(agyBusy)
			want := c.send(tc.event, tc.payload)
			for _, json := range []string{agyIdle, agyBusy} {
				if got := c.status(json); !reflect.DeepEqual(got, want) {
					t.Fatalf("%s replaced hook state: %+v", json, got)
				}
			}
		})
	}
}

func TestAgyStatusOnlyReconcilesObservedForegroundActivity(t *testing.T) {
	c := newHookCard(t, "agy")
	first := c.send("PreInvocation", agyStart)
	if got := c.status(agyIdle); !reflect.DeepEqual(got, first) {
		t.Fatal("startup idle cleared a new turn before any observed activity")
	}
	busy := c.status(agyBusy)
	for _, input := range []string{agyBusy, `null`, `{"agent_state":"idle"}`, `{"agent_state":"idle","conversation_id":"child"}`, `{"agent_state":"idle","conversation_id":"root","session_id":"other"}`, `{"agent_state":"idle","conversation_id":"root","task_count":"0"}`, `{"agent_state":"idle","conversation_id":"root","subagents":[{}]}`, agyIdle + `{}`} {
		if got := c.status(input); !reflect.DeepEqual(got, busy) {
			t.Fatalf("%s modified the card: %+v", input, got)
		}
	}
	// A fresh prompt in the same conversation can arrive before the previous
	// idle callback. A later model invocation in that turn is not a new prompt.
	second := c.send("PreInvocation", agyStart)
	if got := c.status(agyIdle); !reflect.DeepEqual(got, second) {
		t.Fatal("old idle cleared a follow-up prompt")
	}
	c.status(agyBusy)
	c.send("PreInvocation", `{"conversationId":"root","invocationNum":1}`)
	if got := c.status(agyIdle); got.RawState != state.StateIdle {
		t.Fatal("missed interruption after a follow-up model invocation")
	}
	c.send("SessionStart", `{"conversationId":"new"}`)
	newCard := c.send("PreInvocation", `{"conversationId":"new","invocationNum":0}`)
	c.status(agyBusy)
	if got := c.status(agyIdle); !reflect.DeepEqual(got, newCard) {
		t.Fatal("old conversation cleared the new card")
	}
}

func TestAgyStatusAfterCancellationWithBackgroundWork(t *testing.T) {
	c := newHookCard(t, "agy")
	c.send("PreInvocation", agyStart)
	got := c.send("Stop", `{"conversationId":"root","terminationReason":"USER_CANCELED","fullyIdle":false}`)
	if got.RawState != state.StateWorking {
		t.Fatal("cancelling the foreground also cleared background work")
	}
	if got := c.status(agyIdle); got.RawState != state.StateIdle || got.CompletedAt != nil {
		t.Fatal("did not return to idle when background work ended")
	}
}

func TestAgyStatusCannotBindOrTakeOverAnotherAgent(t *testing.T) {
	for _, agent := range []string{"agy", "claude"} {
		t.Run(agent, func(t *testing.T) {
			c := newHookCard(t, agent)
			want := c.send("working", `{}`) // unbound agy
			if agent == "claude" {
				want = c.send("UserPromptSubmit", `{"session_id":"root","prompt":"work"}`)
			}
			for _, payload := range []string{agyBusy, agyIdle} {
				if got := c.status(payload); !reflect.DeepEqual(got, want) {
					t.Fatalf("status callback changed %s card", agent)
				}
			}
		})
	}
}

func TestAgyInFlightIdleCannotClearStillRunningWork(t *testing.T) {
	for _, signal := range []string{"working", "background task", "running subagent", "non-idle Stop", "follow-up invocation"} {
		t.Run(signal, func(t *testing.T) {
			c := newHookCard(t, "agy")
			c.send("PreInvocation", agyStart)
			c.status(agyBusy)
			r, w := io.Pipe()
			defer r.Close()
			defer w.Close()
			done := make(chan error, 1)
			go func() { done <- hooks.ObserveAgyStatus(c.store, "card", r) }()
			if _, err := io.WriteString(w, agyIdle); err != nil {
				t.Fatal(err)
			}
			switch signal {
			case "working":
				c.status(agyBusy)
			case "background task":
				c.status(`{"conversation_id":"root","agent_state":"idle","task_count":1}`)
			case "running subagent":
				c.status(`{"conversation_id":"root","agent_state":"idle","subagents":[{"status":"running"}]}`)
			case "non-idle Stop":
				c.send("Stop", `{"conversationId":"root","fullyIdle":false}`)
			case "follow-up invocation":
				c.send("PreInvocation", `{"conversationId":"root","invocationNum":1}`)
			}
			w.Close()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			got, err := c.store.Load("card")
			if err != nil || got.RawState != state.StateWorking {
				t.Fatalf("stale idle after %s: state=%q err=%v", signal, got.RawState, err)
			}
			if got := c.status(agyIdle); got.RawState != state.StateIdle {
				t.Fatal("fresh idle was not accepted")
			}
		})
	}
}

func TestAgyStatusAlreadyInFlightCannotClearNewActivity(t *testing.T) {
	c := newHookCard(t, "agy")
	c.send("PreInvocation", agyStart)
	c.status(agyBusy)
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	done := make(chan error, 1)
	go func() { done <- hooks.ObserveAgyStatus(c.store, "card", r) }()
	// Writing to a pipe blocks until the observer has started reading it.
	if _, err := io.WriteString(w, agyIdle); err != nil {
		t.Fatal(err)
	}
	c.send("PreInvocation", agyStart)
	want := c.status(agyBusy)
	w.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := c.status(agyBusy); !reflect.DeepEqual(got, want) {
		t.Fatal("in-flight idle overwrote the active turn")
	}
}
