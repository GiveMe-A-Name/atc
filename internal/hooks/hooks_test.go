package hooks_test

import (
	"strings"
	"testing"
	"time"

	"github.com/qixuan/atc/internal/hooks"
	"github.com/qixuan/atc/internal/state"
)

func TestHandleLifecycleAndAutoTitle(t *testing.T) {
	// Isolate from any live ATC tmux session running on the developer machine.
	t.Setenv("ATC_TMUX_SOCKET", "atc-test-none")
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

	// 1. UserPromptSubmit populates auto-title from first prompt and transitions to working.
	_, err = hooks.Handle(store, "claude", "UserPromptSubmit", "sess1", strings.NewReader(`{"prompt":"Fix OAuth token refresh flow"}`))
	if err != nil {
		t.Fatalf("Handle UserPromptSubmit: %v", err)
	}
	got, _ := store.Load("sess1")
	if got.Title != "fix-oauth-token" || got.RawState != state.StateWorking {
		t.Fatalf("after UserPromptSubmit: title=%q state=%q", got.Title, got.RawState)
	}

	// 2. PermissionRequest switches to perm.
	_, err = hooks.Handle(store, "claude", "PermissionRequest", "sess1", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("Handle PermissionRequest: %v", err)
	}
	got, _ = store.Load("sess1")
	if got.RawState != state.StatePerm || got.Reason != "permission" {
		t.Fatalf("after PermissionRequest: %+v", got)
	}

	// 3. Stop marks ready with CompletedAt, preserving existing title.
	_, err = hooks.Handle(store, "claude", "Stop", "sess1", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("Handle Stop: %v", err)
	}
	got, _ = store.Load("sess1")
	if got.RawState != state.StateReady || got.CompletedAt == nil || got.Title != "fix-oauth-token" {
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
