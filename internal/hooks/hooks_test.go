package hooks

import (
	"strings"
	"testing"
	"time"

	"github.com/qixuan/atc/internal/state"
)

func TestSlugFromPrompt(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"Please help me fix the auth token refresh bug", "fix-auth-token"},
		{"帮我重构 rate limit 中间件，加上重试", "重构rate limit 中间"},
		{"add unit tests for sweep reservoir", "add-unit-tests"},
	}
	for _, tc := range cases {
		got := SlugFromPrompt(tc.in)
		if got == "" {
			t.Fatalf("SlugFromPrompt(%q) returned empty", tc.in)
		}
		if tc.in == "Please help me fix the auth token refresh bug" && got != tc.want {
			t.Fatalf("SlugFromPrompt(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestHandleLifecycleAndAutoTitle(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	now := time.Now()
	sess := state.Session{
		ID:        "sess1",
		Sector:    "alpha",
		Agent:     "claude",
		Title:     "new",
		RawState:  state.StateRun,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := store.Save(sess); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// 1. UserPromptSubmit populates auto-title from first prompt.
	_, err = Handle(store, "claude", "UserPromptSubmit", "sess1", strings.NewReader(`{"prompt":"Fix OAuth token refresh flow"}`))
	if err != nil {
		t.Fatalf("Handle UserPromptSubmit: %v", err)
	}
	got, _ := store.Load("sess1")
	if got.Title != "fix-oauth-token" || got.RawState != state.StateRun {
		t.Fatalf("after UserPromptSubmit: title=%q state=%q", got.Title, got.RawState)
	}

	// 2. PermissionRequest switches to red perm.
	_, err = Handle(store, "claude", "PermissionRequest", "sess1", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("Handle PermissionRequest: %v", err)
	}
	got, _ = store.Load("sess1")
	if got.RawState != state.StatePerm || got.Reason != "permission" {
		t.Fatalf("after PermissionRequest: %+v", got)
	}

	// 3. Stop marks ok with CompletedAt, preserving existing title.
	_, err = Handle(store, "claude", "Stop", "sess1", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("Handle Stop: %v", err)
	}
	got, _ = store.Load("sess1")
	if got.RawState != state.StateOK || got.CompletedAt == nil || got.Title != "fix-oauth-token" {
		t.Fatalf("after Stop: %+v", got)
	}

	// 4. AGY hook always returns valid pass-through JSON even for standalone sessions.
	res, err := Handle(store, "agy", "Stop", "", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("Handle agy standalone: %v", err)
	}
	if !strings.Contains(res.Stdout, `"decision"`) {
		t.Fatalf("expected agy JSON stdout, got %q", res.Stdout)
	}

	// 5. AGY Stop with network error transitions to red StateErr (not StatePerm).
	_, err = Handle(store, "agy", "Stop", "sess1", strings.NewReader(`{"terminationReason":"ERROR","error":"ECONNRESET fetch failed"}`))
	if err != nil {
		t.Fatalf("Handle agy error stop: %v", err)
	}
	got, _ = store.Load("sess1")
	if got.RawState != state.StateErr || got.Reason != "network" {
		t.Fatalf("expected err/network, got %+v", got)
	}
}
