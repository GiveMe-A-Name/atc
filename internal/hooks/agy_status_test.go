package hooks_test

import (
	"strings"
	"testing"

	"github.com/qixuan/atc/internal/hooks"
	"github.com/qixuan/atc/internal/state"
)

func TestAgyStopReportsWhetherWorkRemains(t *testing.T) {
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, payload, want, reason string
	}{
		{"background-work", `{"terminationReason":"NO_TOOL_CALL","fullyIdle":false}`, state.StateWorking, ""},
		{"cancelled", `{"terminationReason":"USER_CANCELED","fullyIdle":true}`, state.StateIdle, ""},
		{"completed", `{"terminationReason":"NO_TOOL_CALL","fullyIdle":true}`, state.StateReady, ""},
		{"older-payload", `{}`, state.StateReady, ""},
		{"failed", `{"terminationReason":"ERROR","error":"HTTP 429","fullyIdle":false}`, state.StateErr, "rate limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := state.Session{ID: "session", Agent: "agy"}
			session.SetErr("rate limit")
			if err := store.Save(session); err != nil {
				t.Fatal(err)
			}
			if _, err := hooks.Handle(store, "agy", "Stop", "session", strings.NewReader(tc.payload)); err != nil {
				t.Fatal(err)
			}
			got, err := store.Load("session")
			if err != nil {
				t.Fatal(err)
			}
			if got.Status().RawState != tc.want || got.Status().Reason != tc.reason || (got.Status().CompletedAt != nil) != (tc.want == state.StateReady) {
				t.Fatalf("after Stop: state=%s, reason=%q, completed=%v", got.Status().RawState, got.Status().Reason, got.Status().CompletedAt)
			}
		})
	}
}
