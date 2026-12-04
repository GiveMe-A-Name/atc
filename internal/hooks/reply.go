package hooks

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

const (
	maxPreviewRunes   = 40
	maxTranscriptTail = 256 * 1024
)

var (
	markdownLinkRe  = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	orderedListRe   = regexp.MustCompile(`^\d+[.)]\s+`)
	tableSepLineRe  = regexp.MustCompile(`^\|?[\s:|-]+\|?$`)
	genericHeadings = map[string]bool{
		"summary": true, "overview": true, "result": true, "results": true,
		"changes": true, "done": true, "completed": true, "status": true,
		"总结": true, "摘要": true, "概述": true, "结果": true, "改动概览": true, "修改概览": true,
	}
)

// shouldCaptureReply reports whether this hook event will transition the session
// into StateReady, so transcript I/O can run before acquiring the store write lock.
func shouldCaptureReply(agent, event string, payload map[string]any) bool {
	ev := strings.ToLower(event)
	switch ev {
	case "ok", "done", "ready":
		return true
	case "stop":
		switch agent {
		case "claude":
			backgroundTasks, _ := payload["background_tasks"].([]any)
			return extractError(payload) == "" && len(backgroundTasks) == 0
		case "codex":
			return extractError(payload) == ""
		case "agy":
			reason := strings.ToUpper(firstString(payload, "terminationReason"))
			errMsg := firstString(payload, "error")
			if reason == "ERROR" || errMsg != "" || reason == "USER_CANCELED" {
				return false
			}
			if idle, reported := payload["fullyIdle"].(bool); reported && !idle {
				return false
			}
			return true
		}
	}
	return false
}

// extractReply returns a single-line summary of the agent's latest assistant reply
// from a completion hook payload or its referenced JSONL transcript.
func extractReply(payload map[string]any) string {
	if payload == nil {
		return ""
	}
	if direct := firstString(payload, "last_assistant_message", "lastAssistantMessage", "assistant_message", "reply", "response", "final_message"); direct != "" {
		if summary := summaryFromReply(direct); summary != "" {
			return summary
		}
	}
	if path := firstString(payload, "transcript_path", "transcriptPath"); path != "" {
		if raw := readLatestTranscriptReply(path); raw != "" {
			return summaryFromReply(raw)
		}
	}
	return ""
}

func readLatestTranscriptReply(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return ""
	}
	size := info.Size()
	start := int64(0)
	if size > maxTranscriptTail {
		start = size - maxTranscriptTail
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return ""
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, maxTranscriptTail+1))
	if err != nil || len(data) == 0 {
		return ""
	}
	if start > 0 {
		if nl := bytes.IndexByte(data, '\n'); nl >= 0 {
			data = data[nl+1:]
		}
	}

	lines := bytes.Split(data, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal(line, &entry); err != nil {
			continue
		}
		if text, stop := parseTranscriptEntry(entry); text != "" {
			return text
		} else if stop {
			return ""
		}
	}
	return ""
}

// parseTranscriptEntry extracts assistant reply text from a single JSONL line across
// AGY, Claude Code, and Codex transcripts. It returns stop=true when hitting a human
// user turn boundary so an older turn's reply is never reused.
func parseTranscriptEntry(entry map[string]any) (text string, stop bool) {
	typ := firstString(entry, "type")
	role := strings.ToLower(firstString(entry, "role"))

	// AGY transcript.jsonl
	switch typ {
	case "PLANNER_RESPONSE":
		if strings.EqualFold(firstString(entry, "source"), "MODEL") {
			if c := firstString(entry, "content"); c != "" {
				return c, false
			}
		}
		return "", false
	case "USER_INPUT":
		return "", true
	}

	// Codex transcript JSONL
	switch typ {
	case "event_msg":
		if p, ok := entry["payload"].(map[string]any); ok {
			switch firstString(p, "type") {
			case "agent_message":
				if msg := firstString(p, "message", "text"); msg != "" {
					return msg, false
				}
			case "user_message":
				return "", true
			}
		}
		return "", false
	case "response_item":
		if p, ok := entry["payload"].(map[string]any); ok {
			pRole := strings.ToLower(firstString(p, "role"))
			switch pRole {
			case "assistant":
				if c := extractMessageText(p["content"]); c != "" {
					return c, false
				}
			case "user":
				if hasUserInputText(p["content"]) {
					return "", true
				}
			}
		}
		return "", false
	}

	// Claude Code transcript JSONL (and generic role-based entries)
	if strings.EqualFold(typ, "assistant") || role == "assistant" {
		if msg, ok := entry["message"].(map[string]any); ok {
			if c := extractMessageText(msg["content"]); c != "" {
				return c, false
			}
		}
		if c := extractMessageText(entry["content"]); c != "" {
			return c, false
		}
		return "", false
	}
	if strings.EqualFold(typ, "user") || role == "user" {
		if msg, ok := entry["message"].(map[string]any); ok {
			if isToolResultOnly(msg["content"]) {
				return "", false
			}
		} else if isToolResultOnly(entry["content"]) {
			return "", false
		}
		return "", true
	}

	return "", false
}

func extractMessageText(content any) string {
	switch v := content.(type) {
	case string:
		return strings.TrimSpace(v)
	case []any:
		var parts []string
		for _, item := range v {
			block, ok := item.(map[string]any)
			if !ok {
				continue
			}
			bType := strings.ToLower(firstString(block, "type"))
			if bType != "" && bType != "text" && bType != "output_text" {
				continue
			}
			if t := firstString(block, "text"); t != "" {
				parts = append(parts, t)
			}
		}
		return strings.TrimSpace(strings.Join(parts, "\n"))
	default:
		return ""
	}
}

func hasUserInputText(content any) bool {
	switch v := content.(type) {
	case string:
		return strings.TrimSpace(v) != ""
	case []any:
		for _, item := range v {
			block, ok := item.(map[string]any)
			if !ok {
				continue
			}
			bType := strings.ToLower(firstString(block, "type"))
			if bType != "" && bType != "text" && bType != "input_text" {
				continue
			}
			if firstString(block, "text") != "" {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func isToolResultOnly(content any) bool {
	blocks, ok := content.([]any)
	if !ok || len(blocks) == 0 {
		return false
	}
	sawToolResult := false
	for _, item := range blocks {
		block, ok := item.(map[string]any)
		if !ok {
			return false
		}
		if strings.EqualFold(firstString(block, "type"), "tool_result") {
			sawToolResult = true
			continue
		}
		return false
	}
	return sawToolResult
}

func stripTerminalControls(raw string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, ansi.Strip(raw))
}

func summaryFromReply(raw string) string {
	raw = stripTerminalControls(raw)
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}

	var prose []string
	var fallback []string
	inFence := false
	for _, rawLine := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "```") {
			if len(prose) > 0 && !inFence {
				break
			}
			inFence = !inFence
			continue
		}
		if line == "" {
			continue
		}
		if inFence {
			fallback = append(fallback, line)
			continue
		}
		cleaned, isHeading := cleanReplyLine(line)
		if cleaned == "" {
			continue
		}
		if isHeading && isGenericHeading(cleaned) {
			fallback = append(fallback, cleaned)
			continue
		}
		prose = append(prose, cleaned)
	}

	parts := prose
	if len(parts) == 0 {
		parts = fallback
	}
	return singleLinePreview(strings.Join(parts, " "))
}

func singleLinePreview(text string) string {
	joined := strings.Join(strings.Fields(text), " ")
	runes := []rune(joined)
	if len(runes) <= maxPreviewRunes {
		return joined
	}
	return strings.TrimRight(string(runes[:maxPreviewRunes]), " ") + "..."
}

func cleanReplyLine(line string) (string, bool) {
	if isHorizontalRule(line) || tableSepLineRe.MatchString(line) {
		return "", false
	}
	for strings.HasPrefix(line, ">") {
		line = strings.TrimSpace(strings.TrimPrefix(line, ">"))
	}
	isHeading := false
	if strings.HasPrefix(line, "#") {
		trimmed := strings.TrimLeft(line, "#")
		if trimmed != line && (trimmed == "" || strings.HasPrefix(trimmed, " ")) {
			isHeading = true
			line = strings.TrimSpace(trimmed)
		}
	}
	for _, prefix := range []string{"- ", "* ", "+ "} {
		if strings.HasPrefix(line, prefix) {
			line = strings.TrimSpace(strings.TrimPrefix(line, prefix))
			break
		}
	}
	line = orderedListRe.ReplaceAllString(line, "")
	line = markdownLinkRe.ReplaceAllString(line, "$1")
	line = strings.ReplaceAll(line, "**", "")
	line = strings.ReplaceAll(line, "__", "")
	line = strings.ReplaceAll(line, "`", "")
	line = strings.TrimSpace(line)
	return line, isHeading
}

func isHorizontalRule(line string) bool {
	if len(line) < 3 {
		return false
	}
	ch := line[0]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	count := 0
	for i := 0; i < len(line); i++ {
		if line[i] == ch {
			count++
		} else if line[i] != ' ' {
			return false
		}
	}
	return count >= 3
}

func isGenericHeading(s string) bool {
	norm := strings.ToLower(strings.TrimRight(strings.TrimSpace(s), ":："))
	return genericHeadings[norm]
}
