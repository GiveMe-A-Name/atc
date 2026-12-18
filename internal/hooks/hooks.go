package hooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode"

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

	if strings.EqualFold(event, "exit") {
		return res, store.Delete(sessionID)
	}

	payload, valid := parseJSON(stdin)
	if !valid {
		return res, nil
	}
	ev := strings.ToLower(event)
	if !mainAgentEvent(agent, ev, payload) {
		return res, nil
	}
	current, err := store.Load(sessionID)
	if os.IsNotExist(err) {
		return res, nil
	}
	if err != nil {
		return res, err
	}

	nativeID := extractAgentSessionID(agent, payload)
	bind := nativeID != "" && nativeID != current.AgentSessionID && canBindConversation(current, agent, ev, nativeID, payload)
	accepts := func(s *state.Session) bool {
		if nativeID == "" {
			return true
		}
		if s.Agent != agent {
			return false
		}
		// agy gives the card to each new root conversation on SessionStart.
		if agent == "agy" && ev == "sessionstart" {
			return true
		}
		return s.AgentSessionID == nativeID || (bind && s.AgentSessionID == current.AgentSessionID)
	}
	if !accepts(&current) {
		return res, nil
	}
	var reply string
	if shouldCaptureReply(agent, event, payload) {
		reply = extractReply(payload)
	}

	_, err = store.UpdateIf(sessionID, func(s *state.Session) bool {
		// A different process may have switched conversations during transcript I/O.
		if !accepts(s) {
			return false
		}
		before := *s
		turnID := firstString(payload, "turn_id")
		if agent == "codex" && turnID != s.CodexTurnID {
			if ms := codexTurnMillis(turnID); ms != 0 && ms < codexTurnMillis(s.CodexTurnID) {
				return false
			}
		}
		if nativeID != "" && nativeID != s.AgentSessionID {
			if agent == "agy" && s.AgentSessionID != "" {
				s.SetIdle()
				if !s.TitleLocked {
					s.Title = ""
				}
			}
			s.AgentSessionID = nativeID
			s.AgyActivitySeen = false
			s.CodexTurnID = ""
			s.CodexInterrupted = false
			s.CodexCompacting = false
		}
		if agent == "claude" && ev == "userpromptsubmit" {
			s.ClaudePromptID = firstString(payload, "prompt_id")
		}
		if agent == "codex" && !acceptCodexTurn(s, ev, turnID) {
			return false
		}
		// Update auto-title from the latest substantive user prompt unless manually locked.
		if !s.TitleLocked {
			if prompt := extractPrompt(event, payload); prompt != "" {
				if title := titleFromPrompt(prompt); title != "" {
					s.Title = title
				}
			}
		}

		// Status-line snapshots have no turn ID. Start each root turn unarmed,
		// even when consecutive prompts leave the card visibly working.
		invocation, _ := payload["invocationNum"].(float64)
		agyInvocation := agent == "agy" && ev == "preinvocation"
		if agyInvocation && invocation == 0 {
			s.AgyActivitySeen = false
		}
		applyTransition(s, agent, event, payload, reply, time.Now())
		fullyIdle, reported := payload["fullyIdle"].(bool)
		busyStop := agent == "agy" && ev == "stop" && reported && !fullyIdle
		// A continuing model invocation or non-idle Stop also fences an
		// older status callback, even when the card already says working.
		return *s != before || agyInvocation || busyStop
	})
	if os.IsNotExist(err) {
		return res, nil
	}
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

func applyTransition(s *state.Session, agent, event string, payload map[string]any, reply string, now time.Time) {
	ev := strings.ToLower(event)

	// Universal explicit test/manual states (e.g. `atc hook claude idle|working|ready|ask|perm|err`)
	switch ev {
	case "idle":
		s.SetIdle()
		return
	case "run", "running", "working", "userpromptsubmit", "preinvocation":
		s.SetWorking()
		return
	case "err", "error":
		reason := classifyErrorReason(firstString(payload, "error", "message", "reason"))
		if code, ok := payload["exit_code"].(float64); ok && code > 0 {
			reason = fmt.Sprintf("exit %.0f", code)
		}
		s.SetErr(reason)
		return
	case "perm", "permission":
		s.SetPerm("permission")
		return
	case "permissionrequest":
		if agent == "claude" {
			applyClaudePermission(s, payload)
		} else {
			s.SetPerm("permission")
		}
		return
	case "ask", "confirm":
		s.SetAsk("confirm")
		return
	case "ok", "done", "ready":
		s.SetReady(now)
		s.SetLastReply(reply)
		return
	}

	// Agent-specific lifecycle events
	switch agent {
	case "claude":
		switch ev {
		case "pretooluse":
			if nestedToolName(payload) == "AskUserQuestion" {
				s.SetAsk(questionPreview(payload))
			} else {
				s.ResumeIfCompleted()
			}
		case "interrupt":
			applyClaudeInterrupt(s, payload)
		case "posttooluse", "posttoolusefailure":
			if interrupted, _ := payload["is_interrupt"].(bool); ev == "posttoolusefailure" && interrupted {
				applyClaudeInterrupt(s, payload)
			} else if nestedToolName(payload) == "AskUserQuestion" && s.RawState == state.StateAsk {
				s.SetWorking()
			}
		case "posttoolbatch":
			// Other tools in a parallel batch can finish during an approval prompt.
			if s.RawState == state.StatePerm {
				s.SetWorking()
			}
		case "notification":
			ntype := strings.ToLower(firstString(payload, "notification_type", "type", "matcher", "message"))
			if strings.Contains(ntype, "error") || strings.Contains(ntype, "fail") {
				s.SetErr(classifyErrorReason(ntype))
			} else if strings.Contains(ntype, "permission") {
				applyClaudePermission(s, payload)
			} else if ntype == "elicitation_dialog" && s.RawState != state.StateAsk {
				s.SetAsk(singleLinePreview(stripTerminalControls(firstString(payload, "message"))))
			}
		case "stopfailure":
			s.SetErr(classifyErrorReason(firstString(payload, "error", "error_details")))
		case "stop":
			// Claude reports in-flight work separately from future scheduled wakeups.
			backgroundTasks, _ := payload["background_tasks"].([]any)
			if errMsg := extractError(payload); errMsg != "" {
				s.SetErr(classifyErrorReason(errMsg))
			} else if len(backgroundTasks) > 0 {
				s.SetWorking()
			} else {
				s.SetReady(now)
				s.SetLastReply(reply)
			}
		}

	case "codex":
		switch ev {
		case "precompact":
			s.SetWorking()
		case "postcompact":
			s.SetReady(now)
		case "premodelrequest":
			// /goal can start sampling without UserPromptSubmit.
			switch s.RawState {
			case "", state.StateIdle, state.StateAsk, state.StatePerm, state.StateReady:
				s.SetWorking()
			}
		case "interrupt":
			s.SetIdle()
		case "pretooluse":
			if nestedToolName(payload) == "request_user_input" {
				s.SetAsk(questionPreview(payload))
			}
		case "notification":
			msg := strings.ToLower(firstString(payload, "type", "notification_type", "message"))
			if strings.Contains(msg, "error") || strings.Contains(msg, "fail") {
				s.SetErr(classifyErrorReason(msg))
			} else if strings.Contains(msg, "permission") || strings.Contains(msg, "approval") {
				s.SetPerm("permission")
			} else {
				s.SetAsk("confirm")
			}
		case "stop":
			if errMsg := extractError(payload); errMsg != "" {
				s.SetErr(classifyErrorReason(errMsg))
			} else {
				s.SetReady(now)
				s.SetLastReply(reply)
			}
		case "posttooluse":
			if s.RawState == state.StateAsk && nestedToolName(payload) == "request_user_input" {
				s.SetWorking()
			}
		}

	case "agy":
		switch ev {
		case "pretooluse":
			// Hooked specifically on ask_question matcher
			if toolName := nestedToolName(payload); strings.Contains(strings.ToLower(toolName), "ask_question") {
				s.SetAsk("confirm")
			}
		case "posttooluse":
			if s.RawState == state.StateAsk && nestedToolName(payload) == "ask_question" {
				s.SetWorking()
			}
		case "stop":
			reason := strings.ToUpper(firstString(payload, "terminationReason"))
			errMsg := firstString(payload, "error")
			if reason == "ERROR" || errMsg != "" {
				s.SetErr(classifyErrorReason(errMsg))
			} else if idle, reported := payload["fullyIdle"].(bool); reported && !idle {
				s.SetWorking()
				s.AgyActivitySeen = true // the hook itself confirms background work
			} else if reason == "USER_CANCELED" {
				s.SetIdle()
			} else {
				s.SetReady(now)
				s.SetLastReply(reply)
			}
		}
	}
}

// Claude can accept another prompt while the interrupt hook is still running.
// Older sessions without a prompt ID use the conversation and active state alone.
func applyClaudeInterrupt(s *state.Session, payload map[string]any) {
	if s.ClaudePromptID != "" && s.ClaudePromptID != firstString(payload, "prompt_id") {
		return
	}
	switch s.RawState {
	case state.StateWorking, state.StateAsk, state.StatePerm:
		s.SetIdle()
	}
}

// Claude uses permission prompts for both tool approvals and questions. A
// reminder without a tool name must not replace a more specific pending ask.
func applyClaudePermission(s *state.Session, payload map[string]any) {
	tool := nestedToolName(payload)
	if tool == "AskUserQuestion" {
		if preview := questionPreview(payload); preview != "" || s.RawState != state.StateAsk {
			s.SetAsk(preview)
		}
	} else if tool != "" || s.RawState != state.StateAsk {
		s.SetPerm("permission")
	}
}

func questionPreview(payload map[string]any) string {
	input, _ := payload["tool_input"].(map[string]any)
	questions, _ := input["questions"].([]any)
	var parts []string
	for _, item := range questions {
		q, _ := item.(map[string]any)
		if text := firstString(q, "question"); text != "" {
			parts = append(parts, text)
		}
	}
	return singleLinePreview(stripTerminalControls(strings.Join(parts, " · ")))
}

// Empty stdin is valid for manual hooks. Malformed or truncated native JSON
// cannot safely be routed as an event without a conversation ID.
func parseJSON(r io.Reader) (map[string]any, bool) {
	if r == nil {
		return nil, true
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || len(data) > limit {
		return nil, false
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, true
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil || m == nil {
		return nil, false
	}
	return m, true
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

func extractAgentSessionID(agent string, payload map[string]any) string {
	if payload == nil || firstString(payload, "agent_id") != "" {
		return ""
	}
	var raw string
	switch agent {
	case "agy":
		raw = firstString(payload, "conversationId", "conversation_id", "session_id")
	case "claude", "codex":
		raw = firstString(payload, "session_id", "sessionId")
	default:
		raw = firstString(payload, "session_id", "sessionId", "conversationId", "conversation_id")
	}
	return sanitizeSessionID(raw)
}

func sanitizeSessionID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return ""
		}
	}
	return s
}

func extractPrompt(event string, m map[string]any) string {
	switch strings.ToLower(event) {
	case "userpromptsubmit", "preinvocation":
		return firstString(m, "prompt", "user_prompt", "userPrompt", "lastUserInput", "input", "message")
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
	case strings.Contains(low, "429") || strings.Contains(low, "rate limit") || strings.Contains(low, "rate_limit") || strings.Contains(low, "quota"):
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
