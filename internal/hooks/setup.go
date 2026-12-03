package hooks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type SetupReport struct {
	Target  string
	Path    string
	Status  string
	Details string
}

// SetupAll non-destructively installs ATC hooks into Claude Code, Codex CLI, and AGY CLI configs.
// If dryRun is true, it only reports what would be updated without writing files.
func SetupAll(atcBin string, dryRun bool) ([]SetupReport, error) {
	if atcBin == "" {
		if exe, err := os.Executable(); err == nil {
			atcBin = exe
		} else {
			atcBin = "atc"
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	var reports []SetupReport
	reports = append(reports, setupClaude(filepath.Join(home, ".claude", "settings.json"), atcBin, dryRun))
	reports = append(reports, setupCodex(filepath.Join(home, ".codex", "hooks.json"), atcBin, dryRun))
	reports = append(reports, setupAgy(filepath.Join(home, ".gemini", "config", "hooks.json"), atcBin, dryRun))
	return reports, nil
}

func setupClaude(path, atcBin string, dryRun bool) SetupReport {
	rep := SetupReport{Target: "claude", Path: path}
	root := readJSONMap(path)
	hooksMap := ensureMap(root, "hooks")

	events := []struct {
		name    string
		matcher string
	}{
		{"UserPromptSubmit", ""},
		{"PreToolUse", ""},
		{"PermissionRequest", ""},
		{"Notification", "permission_prompt|idle_prompt|elicitation_dialog"},
		{"Stop", ""},
	}

	changed := false
	for _, ev := range events {
		if upsertGroupedHook(hooksMap, ev.name, ev.matcher, atcBin, "claude") {
			changed = true
		}
	}
	if !changed {
		rep.Status = "up-to-date"
		return rep
	}
	if dryRun {
		rep.Status = "would-update"
		return rep
	}
	if err := writeJSONMap(path, root); err != nil {
		rep.Status = "error"
		rep.Details = err.Error()
		return rep
	}
	rep.Status = "installed"
	return rep
}

func setupCodex(path, atcBin string, dryRun bool) SetupReport {
	rep := SetupReport{Target: "codex", Path: path}
	root := readJSONMap(path)
	hooksMap := ensureMap(root, "hooks")

	events := []struct {
		name    string
		matcher string
	}{
		{"UserPromptSubmit", ""},
		{"PreModelRequest", ""},
		{"PermissionRequest", ""},
		{"PostToolUse", ""},
		{"Stop", ""},
	}

	changed := false
	for _, ev := range events {
		if upsertGroupedHook(hooksMap, ev.name, ev.matcher, atcBin, "codex") {
			changed = true
		}
	}
	if !changed {
		rep.Status = "up-to-date"
		return rep
	}
	if dryRun {
		rep.Status = "would-update"
		rep.Details = "Run /hooks inside codex once to trust new hooks"
		return rep
	}
	if err := writeJSONMap(path, root); err != nil {
		rep.Status = "error"
		rep.Details = err.Error()
		return rep
	}
	rep.Status = "installed"
	rep.Details = "Run /hooks inside codex once to trust new hooks"
	return rep
}

func setupAgy(path, atcBin string, dryRun bool) SetupReport {
	rep := SetupReport{Target: "agy", Path: path}
	root := readJSONMap(path)

	// AGY hooks.json uses top-level named hook specs, e.g. {"atc": { ... }}.
	atcSpec := map[string]any{
		"enabled": true,
		"PreInvocation": []any{
			map[string]any{
				"type":    "command",
				"command": fmt.Sprintf("%q hook agy PreInvocation", atcBin),
			},
		},
		"PreToolUse": []any{
			map[string]any{
				"matcher": "ask_question",
				"hooks": []any{
					map[string]any{
						"type":    "command",
						"command": fmt.Sprintf("%q hook agy PreToolUse", atcBin),
					},
				},
			},
		},
		"PostToolUse": []any{
			map[string]any{
				"matcher": ".*",
				"hooks": []any{
					map[string]any{
						"type":    "command",
						"command": fmt.Sprintf("%q hook agy PostToolUse", atcBin),
					},
				},
			},
		},
		"Stop": []any{
			map[string]any{
				"type":    "command",
				"command": fmt.Sprintf("%q hook agy Stop", atcBin),
			},
		},
	}

	prev, _ := json.Marshal(root["atc"])
	next, _ := json.Marshal(atcSpec)
	if string(prev) == string(next) {
		rep.Status = "up-to-date"
		return rep
	}
	root["atc"] = atcSpec
	if dryRun {
		rep.Status = "would-update"
		return rep
	}
	if err := writeJSONMap(path, root); err != nil {
		rep.Status = "error"
		rep.Details = err.Error()
		return rep
	}
	rep.Status = "installed"
	return rep
}

func quoteBin(p string) string {
	if strings.ContainsAny(p, " \t'\"&|;()$<>`\\*?[]#~") {
		return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
	}
	return p
}

func makeGroupedEntry(matcher, cmd string) map[string]any {
	entry := map[string]any{
		"hooks": []any{
			map[string]any{"type": "command", "command": cmd, "timeout": 5},
		},
	}
	if matcher != "" {
		entry["matcher"] = matcher
	}
	return entry
}

// Match commands written by setup-hooks, including an earlier install of the same binary.
func installedHookCommand(command, args, atcBin string) bool {
	oldBin, ok := strings.CutSuffix(command, args)
	if !ok {
		return false
	}
	if len(oldBin) >= 2 && oldBin[0] == '\'' && oldBin[len(oldBin)-1] == '\'' {
		oldBin = strings.ReplaceAll(oldBin[1:len(oldBin)-1], `'\''`, "'")
	}
	name := filepath.Base(oldBin)
	return (name == "atc" || name == filepath.Base(atcBin)) && command == quoteBin(oldBin)+args
}

func upsertGroupedHook(hooksMap map[string]any, eventName, matcher, atcBin, agent string) bool {
	args := " hook " + agent + " " + eventName
	cmd := quoteBin(atcBin) + args
	var list []any
	if existing, ok := hooksMap[eventName].([]any); ok {
		list = existing
	}
	desiredHandler := map[string]any{"type": "command", "command": cmd, "timeout": 5}
	desiredHandlerJSON, _ := json.Marshal(desiredHandler)

	changed := false
	// Check if an ATC hook handler already exists for this event, preserving any sibling handlers.
	for i, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		inner, ok := m["hooks"].([]any)
		if !ok {
			continue
		}
		for j, h := range inner {
			hm, ok := h.(map[string]any)
			if !ok {
				continue
			}
			if existingCmd, ok := hm["command"].(string); ok && installedHookCommand(existingCmd, args, atcBin) {
				existingHandlerJSON, _ := json.Marshal(hm)
				existingMatcher, hasMatcher := m["matcher"]
				matcherMatches := (!hasMatcher && matcher == "") || (hasMatcher && fmt.Sprint(existingMatcher) == matcher)
				if !matcherMatches && len(inner) > 1 {
					// Move only ATC to its own group so siblings keep their matcher.
					m["hooks"] = append(inner[:j], inner[j+1:]...)
					changed = true
					break
				}
				if string(existingHandlerJSON) == string(desiredHandlerJSON) && matcherMatches {
					return changed
				}
				inner[j] = desiredHandler
				m["hooks"] = inner
				if len(inner) == 1 {
					if matcher == "" {
						delete(m, "matcher")
					} else {
						m["matcher"] = matcher
					}
				}
				list[i] = m
				hooksMap[eventName] = list
				return true
			}
		}
	}
	list = append(list, makeGroupedEntry(matcher, cmd))
	hooksMap[eventName] = list
	return true
}

func readJSONMap(path string) map[string]any {
	data, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{}
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil || m == nil {
		return map[string]any{}
	}
	return m
}

func writeJSONMap(path string, m map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func ensureMap(parent map[string]any, key string) map[string]any {
	if existing, ok := parent[key].(map[string]any); ok && existing != nil {
		return existing
	}
	m := map[string]any{}
	parent[key] = m
	return m
}
