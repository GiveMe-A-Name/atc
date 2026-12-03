package hooks

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/qixuan/atc/internal/state"
	"github.com/qixuan/atc/internal/zmx"
)

// Result contains the optional stdout response required by certain agent hook contracts
// (e.g., agy expects valid JSON on stdout).
type Result struct {
	Stdout string
}

// Handle processes a hook event emitted by claude, codex, or agy.
// If sessionID is empty, ATC_SESSION_ID from the environment is used.
// If still empty, this invocation belongs to a standalone session outside ATC and is a clean no-op.
func Handle(store *state.Store, agent, event, sessionID string, stdin io.Reader) (Result, error) {
	var res Result
	agent = strings.ToLower(strings.TrimSpace(agent))
	event = strings.TrimSpace(event)

	// Always produce a safe pass-through JSON response for agy hooks even on no-op.
	if agent == "agy" {
		res.Stdout = agyPassThrough(event)
	}

	if sessionID == "" {
		sessionID = strings.TrimSpace(os.Getenv("ATC_SESSION_ID"))
	}
	if sessionID == "" {
		sessionID = zmx.ResolveSessionIDFromPID(os.Getppid())
	}
	if sessionID == "" {
		return res, nil
	}

	payload := parseJSON(stdin)
	switch {
	case agent == "codex" && strings.EqualFold(event, "PreModelRequest"):
		if !isCodexForegroundRequest(payload) {
			return res, nil
		}
	case agent == "claude" && strings.EqualFold(event, "PreToolUse"):
		if payload == nil || firstString(payload, "agent_id") != "" {
			return res, nil
		}
	}
	now := time.Now()

	// Ensure session exists; if missing, ignore gracefully.
	if _, err := store.Load(sessionID); err != nil {
		if os.IsNotExist(err) {
			return res, nil
		}
		return res, err
	}

	_, err := store.Update(sessionID, func(s *state.Session) {
		// Update auto-title from the latest substantive user prompt unless manually locked.
		if !s.TitleLocked {
			if prompt := extractPrompt(event, payload); prompt != "" {
				if title := titleFromPrompt(prompt); title != "" {
					s.Title = title
				}
			}
		}

		applyTransition(s, agent, event, payload, now)
	})
	return res, err
}

func agyPassThrough(event string) string {
	switch event {
	case "Stop":
		return `{"decision":"stop"}`
	case "PreToolUse":
		// Only hooked for ask_question matcher so allowing is always safe.
		return `{"decision":"allow"}`
	default:
		return `{}`
	}
}

func applyTransition(s *state.Session, agent, event string, payload map[string]any, now time.Time) {
	ev := strings.ToLower(event)

	// Universal explicit test/manual states (e.g. `atc hook claude idle|working|ready|ask|perm|err`)
	switch ev {
	case "idle":
		setActivity(s, state.StateIdle)
		return
	case "run", "running", "working", "userpromptsubmit", "preinvocation":
		setActivity(s, state.StateWorking)
		return
	case "err", "error":
		s.RawState = state.StateErr
		s.Reason = classifyErrorReason(firstString(payload, "error", "message", "reason"))
		if code, ok := payload["exit_code"].(float64); ok && code > 0 {
			s.Reason = fmt.Sprintf("exit %.0f", code)
		}
		s.PendingToolAt = nil
		return
	case "perm", "permission", "permissionrequest":
		s.RawState = state.StatePerm
		s.Reason = "permission"
		s.PendingToolAt = nil
		return
	case "ask", "confirm":
		s.RawState = state.StateAsk
		s.Reason = "confirm"
		s.PendingToolAt = nil
		return
	case "ok", "done", "ready":
		markCompleted(s, now)
		return
	}

	// Agent-specific lifecycle events
	switch agent {
	case "claude":
		switch ev {
		case "pretooluse":
			resumeCompleted(s)
		case "notification":
			ntype := strings.ToLower(firstString(payload, "notification_type", "type", "matcher", "message"))
			if strings.Contains(ntype, "error") || strings.Contains(ntype, "fail") {
				s.RawState = state.StateErr
				s.Reason = classifyErrorReason(ntype)
			} else if strings.Contains(ntype, "permission") {
				s.RawState = state.StatePerm
				s.Reason = "permission"
			} else {
				s.RawState = state.StateAsk
				s.Reason = "confirm"
			}
		case "stop":
			// Claude reports in-flight work separately from future scheduled wakeups.
			backgroundTasks, _ := payload["background_tasks"].([]any)
			if errMsg := extractError(payload); errMsg != "" {
				s.RawState = state.StateErr
				s.Reason = classifyErrorReason(errMsg)
			} else if len(backgroundTasks) > 0 {
				setActivity(s, state.StateWorking)
			} else {
				markCompleted(s, now)
			}
		}

	case "codex":
		switch ev {
		case "premodelrequest":
			resumeCompleted(s)
		case "notification":
			msg := strings.ToLower(firstString(payload, "type", "notification_type", "message"))
			if strings.Contains(msg, "error") || strings.Contains(msg, "fail") {
				s.RawState = state.StateErr
				s.Reason = classifyErrorReason(msg)
			} else if strings.Contains(msg, "permission") || strings.Contains(msg, "approval") {
				s.RawState = state.StatePerm
				s.Reason = "permission"
			} else {
				s.RawState = state.StateAsk
				s.Reason = "confirm"
			}
		case "stop":
			if errMsg := extractError(payload); errMsg != "" {
				s.RawState = state.StateErr
				s.Reason = classifyErrorReason(errMsg)
			} else {
				markCompleted(s, now)
			}
		case "posttooluse":
			if s.RawState == state.StatePerm || s.RawState == state.StateErr {
				setActivity(s, state.StateWorking)
			}
		}

	case "agy":
		switch ev {
		case "pretooluse":
			// Hooked specifically on ask_question matcher
			if toolName := nestedToolName(payload); strings.Contains(strings.ToLower(toolName), "ask_question") {
				s.RawState = state.StateAsk
				s.Reason = "confirm"
			}
		case "posttooluse":
			if s.RawState == state.StateAsk || s.RawState == state.StatePerm || s.RawState == state.StateErr {
				setActivity(s, state.StateWorking)
			}
			s.PendingToolAt = nil
		case "stop":
			reason := strings.ToUpper(firstString(payload, "terminationReason"))
			errMsg := firstString(payload, "error")
			if reason == "ERROR" || errMsg != "" {
				s.RawState = state.StateErr
				s.Reason = classifyErrorReason(errMsg)
			} else if idle, reported := payload["fullyIdle"].(bool); reported && !idle {
				setActivity(s, state.StateWorking)
			} else if reason == "USER_CANCELED" {
				setActivity(s, state.StateIdle)
			} else {
				markCompleted(s, now)
			}
		}
	}
}

func isCodexForegroundRequest(payload map[string]any) bool {
	if payload == nil || firstString(payload, "agent_id") != "" {
		return false
	}
	// Descendants share the root session ID but issue requests on their own thread.
	sessionID := firstString(payload, "session_id")
	threadID := firstString(payload, "thread_id")
	if threadID != "" && sessionID != "" && threadID != sessionID {
		return false
	}
	switch firstString(payload, "kind") {
	case "", "sampling", "foreground_compaction":
		return true
	default:
		return false
	}
}

func resumeCompleted(s *state.Session) {
	if s.RawState == state.StateReady || s.RawState == "ok" {
		setActivity(s, state.StateWorking)
	}
}

func setActivity(s *state.Session, activity string) {
	s.RawState = activity
	s.Reason = ""
	s.CompletedAt = nil
	s.SeenAfterComplete = false
	s.PendingToolAt = nil
}

func markCompleted(s *state.Session, now time.Time) {
	s.RawState = state.StateReady
	s.Reason = ""
	t := now
	s.CompletedAt = &t
	s.SeenAfterComplete = false
	s.PendingToolAt = nil
}

func parseJSON(r io.Reader) map[string]any {
	if r == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(r, 1<<20))
	if err != nil || len(data) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil
	}
	return m
}

func firstString(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func extractPrompt(event string, m map[string]any) string {
	if p := firstString(m, "prompt", "user_prompt", "userPrompt", "lastUserInput"); p != "" {
		return p
	}
	switch strings.ToLower(event) {
	case "userpromptsubmit", "preinvocation":
		return firstString(m, "input", "message")
	default:
		return ""
	}
}

func extractError(m map[string]any) string {
	if m == nil {
		return ""
	}
	if isErr, ok := m["is_error"].(bool); ok && isErr {
		if msg := firstString(m, "error", "message", "stop_reason"); msg != "" {
			return msg
		}
		return "error"
	}
	if sr := strings.ToLower(firstString(m, "stop_reason", "terminationReason")); sr == "error" || strings.Contains(sr, "error") {
		if msg := firstString(m, "error", "message"); msg != "" {
			return msg
		}
		return "error"
	}
	return firstString(m, "error")
}

func classifyErrorReason(msg string) string {
	low := strings.ToLower(strings.TrimSpace(msg))
	switch {
	case low == "":
		return "error"
	case strings.Contains(low, "429") || strings.Contains(low, "rate limit") || strings.Contains(low, "quota"):
		return "rate limit"
	case strings.Contains(low, "timeout") || strings.Contains(low, "timed out") || strings.Contains(low, "etimedout"):
		return "timeout"
	case strings.Contains(low, "network") || strings.Contains(low, "econnreset") || strings.Contains(low, "connection") || strings.Contains(low, "dns") || strings.Contains(low, "fetch failed"):
		return "network"
	case strings.Contains(low, "502") || strings.Contains(low, "503") || strings.Contains(low, "500") || strings.Contains(low, "529") || strings.Contains(low, "overloaded") || strings.Contains(low, "upstream"):
		return "upstream"
	default:
		return "error"
	}
}

func nestedToolName(m map[string]any) string {
	if m == nil {
		return ""
	}
	if s := firstString(m, "tool_name", "toolName"); s != "" {
		return s
	}
	if tc, ok := m["toolCall"].(map[string]any); ok {
		return firstString(tc, "name")
	}
	return ""
}

// Rename updates a session title explicitly (useful for `atc rename` or external title helpers).
func Rename(store *state.Store, sessionID, title string) error {
	if sessionID == "" {
		sessionID = strings.TrimSpace(os.Getenv("ATC_SESSION_ID"))
	}
	if sessionID == "" {
		return fmt.Errorf("missing session id (set ATC_SESSION_ID or pass --session)")
	}
	_, err := store.Update(sessionID, func(s *state.Session) {
		s.Title = strings.TrimSpace(title)
		s.TitleLocked = s.Title != ""
	})
	return err
}
