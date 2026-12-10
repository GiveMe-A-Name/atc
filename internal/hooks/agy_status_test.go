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
		{"cancelled-with-background-work", `{"terminationReason":"USER_CANCELED","fullyIdle":false}`, state.StateWorking, ""},
		{"completed", `{"terminationReason":"NO_TOOL_CALL","fullyIdle":true}`, state.StateReady, ""},
		{"older-payload", `{}`, state.StateReady, ""},
		{"failed", `{"terminationReason":"ERROR","error":"HTTP 429","fullyIdle":false}`, state.StateErr, "rate limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := store.Save(state.Session{ID: "session", Agent: "agy", RawState: state.StateErr, Reason: "rate limit"}); err != nil {
				t.Fatal(err)
			}
			if _, err := hooks.Handle(store, "agy", "Stop", "session", strings.NewReader(tc.payload)); err != nil {
				t.Fatal(err)
			}
			got, err := store.Load("session")
			if err != nil {
				t.Fatal(err)
			}
			if got.RawState != tc.want || got.Reason != tc.reason || (got.CompletedAt != nil) != (tc.want == state.StateReady) {
				t.Fatalf("after Stop: state=%s, reason=%q, completed=%v", got.RawState, got.Reason, got.CompletedAt)
			}
		})
	}
}
