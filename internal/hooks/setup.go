package hooks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/qixuan/atc/internal/atomicfile"
)

type SetupReport struct {
	Target  string
	Path    string
	Status  string
	Details string
}

// A Homebrew keg is replaced on upgrade. Use its prefix link only when it
// actually points to this executable, not another installation of atc.
func defaultHookBin() string {
	exe, err := os.Executable()
	if err != nil {
		return "atc"
	}
	bin := filepath.Dir(exe)
	rack := filepath.Dir(filepath.Dir(bin)) // Cellar/atc/<version>/bin -> Cellar/atc
	cellar := filepath.Dir(rack)
	if filepath.Base(exe) != "atc" || filepath.Base(bin) != "bin" || filepath.Base(rack) != "atc" || filepath.Base(cellar) != "Cellar" {
		return exe
	}
	current, err := os.Stat(exe)
	if err != nil {
		return exe
	}
	prefix := filepath.Dir(cellar)
	for _, link := range []string{filepath.Join(prefix, "bin", "atc"), filepath.Join(prefix, "opt", "atc", "bin", "atc")} {
		if linked, err := os.Stat(link); err == nil && os.SameFile(current, linked) {
			return link
		}
	}
	return exe
}

// SetupAll non-destructively installs ATC hooks into Claude Code, Codex CLI, and AGY CLI configs.
// If dryRun is true, it only reports what would be updated without writing files.
func SetupAll(atcBin string, dryRun bool) ([]SetupReport, error) {
	if atcBin == "" {
		atcBin = defaultHookBin()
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
	root, err := readJSONMap(path)
	if err != nil {
		rep.Status = "error"
		rep.Details = err.Error()
		return rep
	}
	hooksMap := ensureMap(root, "hooks")

	events := []struct {
		name    string
		matcher string
	}{
		{"UserPromptSubmit", ""},
		{"PreToolUse", ""},
		{"PostToolUse", "AskUserQuestion"},
		{"PostToolBatch", ""},
		{"PostToolUseFailure", ""},
		{"PermissionRequest", ""},
		{"Notification", "permission_prompt|elicitation_dialog"},
		{"Stop", ""},
		{"StopFailure", ""},
		{"Interrupt", ""},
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
	root, err := readJSONMap(path)
	if err != nil {
		rep.Status = "error"
		rep.Details = err.Error()
		return rep
	}
	hooksMap := ensureMap(root, "hooks")

	events := []struct {
		name    string
		matcher string
	}{
		{"UserPromptSubmit", ""},
		{"PreModelRequest", ""},
		{"PreCompact", "manual"},
		{"PostCompact", "manual"},
		{"PreToolUse", "request_user_input"},
		{"Interrupt", ""},
		{"PermissionRequest", ""},
		{"PostToolUse", "request_user_input"},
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
	root, err := readJSONMap(path)
	if err != nil {
		rep.Status = "error"
		rep.Details = err.Error()
		return rep
	}

	// AGY hooks.json uses top-level named hook specs, e.g. {"atc": { ... }}.
	quotedBin := quoteBin(atcBin)
	atcSpec := map[string]any{
		"enabled":      true,
		"SessionStart": []any{map[string]any{"type": "command", "command": quotedBin + " hook agy SessionStart"}},
		"PreInvocation": []any{
			map[string]any{
				"type":    "command",
				"command": quotedBin + " hook agy PreInvocation",
			},
		},
		"PreToolUse": []any{
			map[string]any{
				"matcher": "ask_question",
				"hooks": []any{
					map[string]any{
						"type":    "command",
						"command": quotedBin + " hook agy PreToolUse",
					},
				},
			},
		},
		"PostToolUse": []any{
			map[string]any{
				"matcher": "ask_question",
				"hooks": []any{
					map[string]any{
						"type":    "command",
						"command": quotedBin + " hook agy PostToolUse",
					},
				},
			},
		},
		"Stop": []any{
			map[string]any{
				"type":    "command",
				"command": quotedBin + " hook agy Stop",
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

// Match commands written by setup-hooks, including an earlier install of the same binary.
func installedHookCommand(command, args, atcBin string) bool {
	rawBin, ok := strings.CutSuffix(command, args)
	if !ok {
		return false
	}
	oldBin := rawBin
	if len(rawBin) >= 2 && rawBin[0] == '\'' && rawBin[len(rawBin)-1] == '\'' {
		oldBin = strings.ReplaceAll(rawBin[1:len(rawBin)-1], `'\''`, "'")
		if command != quoteBin(oldBin)+args {
			return false
		}
	} else if len(rawBin) >= 2 && rawBin[0] == '"' && rawBin[len(rawBin)-1] == '"' {
		// Accept legacy Go-%q double-quoted paths written by older versions of setup-hooks.
		unquoted, err := strconv.Unquote(rawBin)
		if err != nil {
			return false
		}
		oldBin = unquoted
	} else if command != quoteBin(oldBin)+args {
		return false
	}
	name := filepath.Base(oldBin)
	return name == "atc" || name == filepath.Base(atcBin)
}

func upsertGroupedHook(hooksMap map[string]any, eventName, matcher, atcBin, agent string) bool {
	args := " hook " + agent + " " + eventName
	cmd := quoteBin(atcBin) + args
	var list []any
	if existing, ok := hooksMap[eventName].([]any); ok {
		list = existing
	}
	desiredHandler := map[string]any{"type": "command", "command": cmd, "timeout": 5}
	if agent == "codex" && eventName == "Interrupt" {
		desiredHandler["timeout"] = 3
	}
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
	entry := map[string]any{"hooks": []any{desiredHandler}}
	if matcher != "" {
		entry["matcher"] = matcher
	}
	list = append(list, entry)
	hooksMap[eventName] = list
	return true
}

func readJSONMap(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	if strings.TrimSpace(string(data)) == "" {
		return map[string]any{}, nil
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("invalid JSON in %s: %w", path, err)
	}
	if m == nil {
		return nil, fmt.Errorf("expected JSON object in %s", path)
	}
	return m, nil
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
	return atomicfile.Write(path, data, 0o644)
}

func ensureMap(parent map[string]any, key string) map[string]any {
	if existing, ok := parent[key].(map[string]any); ok && existing != nil {
		return existing
	}
	m := map[string]any{}
	parent[key] = m
	return m
}
