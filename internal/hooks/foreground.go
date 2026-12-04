package hooks

import (
	"encoding/json"
	"io"
	"os"
	"strconv"

	"github.com/qixuan/atc/internal/state"
)

// The terminal identifies the ATC card. Descendants and Codex feature threads
// inherit that terminal, so exclude them before reading a reply or changing it.
func mainAgentEvent(agent, event string, p map[string]any) bool {
	if firstString(p, "agent_id") != "" {
		return false
	}
	switch agent {
	case "claude":
		if event == "pretooluse" || event == "posttooluse" || event == "posttoolusefailure" {
			return p != nil
		}
	case "codex":
		if path, present := p["transcript_path"]; present && path == nil {
			return false // Recap and automatic titles run in ephemeral threads.
		}
		id, thread := firstString(p, "session_id"), firstString(p, "thread_id")
		if id != "" && thread != "" && id != thread {
			return false
		}
		if event == "premodelrequest" {
			switch firstString(p, "kind") {
			case "", "sampling", "foreground_compaction":
				return p != nil
			default:
				return false
			}
		}
	}
	return true
}

func canBindConversation(s state.Session, agent, event, id string, p map[string]any) bool {
	if agent != s.Agent {
		return false
	}
	switch agent {
	case "claude":
		return event == "userpromptsubmit"
	case "agy":
		return s.AgentSessionID == "" && (event == "sessionstart" || event == "preinvocation")
	case "codex":
		if event != "userpromptsubmit" && !(event == "premodelrequest" && s.AgentSessionID == "" && firstString(p, "kind") == "sampling") {
			return false
		}
		if path := firstString(p, "transcript_path"); path != "" {
			return codexUserTranscript(path, id, s.AgentSessionID == "")
		}
		// Older hook payloads omit the transcript field.
		return s.AgentSessionID == ""
	}
	return false
}

func codexUserTranscript(path, id string, unbound bool) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	var meta struct {
		Type    string
		Payload struct {
			ID           string
			Source       string
			ThreadSource string `json:"thread_source"`
		}
	}
	if err := json.NewDecoder(io.LimitReader(file, 1<<20)).Decode(&meta); err != nil {
		return false
	}
	if meta.Type != "session_meta" || meta.Payload.ID != id {
		return false
	}
	switch meta.Payload.Source {
	case "cli":
		return meta.Payload.ThreadSource == "" || meta.Payload.ThreadSource == "user"
	case "exec":
		// A configured ATC command can start codex exec directly. A nested
		// exec inside a bound interactive session must not replace its owner.
		return unbound && meta.Payload.ThreadSource == "user"
	}
	return false
}

// Codex generates UUIDv7 turn IDs. Their millisecond timestamp lets a late
// prompt or sampling event be distinguished from a new turn, even after /new.
// Older clients with opaque turn IDs still use the ownership and event checks.
func codexTurnMillis(id string) uint64 {
	if len(id) != 36 || id[8] != '-' || id[14] != '7' {
		return 0
	}
	ms, _ := strconv.ParseUint(id[:8]+id[9:13], 16, 48)
	return ms
}

// Stop/approval/tool hooks from an interrupted or superseded turn can arrive
// after the next prompt. /goal can start its next turn directly with sampling.
func acceptCodexTurn(s *state.Session, event, turn string) bool {
	if turn == "" {
		return true
	}
	if turn != s.CodexTurnID {
		if s.CodexTurnID != "" && event != "userpromptsubmit" && !(event == "premodelrequest" && (s.RawState == state.StateReady || s.RawState == state.StateIdle)) {
			return false
		}
		s.CodexTurnID = turn
		s.CodexInterrupted = false
	}
	if s.CodexInterrupted {
		return false
	}
	if event == "interrupt" {
		s.CodexInterrupted = true
	}
	return true
}
