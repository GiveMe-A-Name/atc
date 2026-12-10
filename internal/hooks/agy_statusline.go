package hooks

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/qixuan/atc/internal/state"
)

// ObserveAgyStatus reconciles an already-bound card. The status line reports
// activity, not why a turn ended: it must never bind, resume or complete a card.
func ObserveAgyStatus(store *state.Store, sessionID string, input io.Reader) error {
	started := time.Now()
	if sessionID == "" || filepath.Base(sessionID) != sessionID || input == nil {
		return nil
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(input, limit+1))
	if err != nil || len(data) > limit {
		return err
	}
	var p struct {
		ConversationID string                    `json:"conversation_id"`
		SessionID      string                    `json:"session_id"`
		State          string                    `json:"agent_state"`
		TaskCount      int                       `json:"task_count"`
		PendingInputs  int                       `json:"pending_input_count"`
		Confirming     bool                      `json:"tool_confirmation_pending"`
		Subagents      []struct{ Status string } `json:"subagents"`
	}
	if json.Unmarshal(data, &p) != nil || p.ConversationID == "" || (p.SessionID != "" && p.SessionID != p.ConversationID) || p.TaskCount < 0 || p.PendingInputs < 0 {
		return nil
	}
	active := false
	switch p.State {
	case "working", "tool_use", "reviewing":
		active = true
	case "idle":
		active = p.TaskCount > 0 || p.Confirming || p.PendingInputs > 0
		for _, sub := range p.Subagents {
			switch sub.Status {
			case "running":
				active = true
			case "completed":
			default:
				return nil // unknown activity must not clear the card
			}
		}
	default:
		return nil
	}

	err = store.ReconcileAgyActivity(sessionID, p.ConversationID, active, started)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
