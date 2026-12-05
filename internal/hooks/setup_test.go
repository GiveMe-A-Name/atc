package hooks_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/qixuan/atc/internal/hooks"
)

func TestSetupActivityHooksPreservesOtherCommands(t *testing.T) {
	for _, tc := range []struct{ agent, path, event, matcher string }{
		{"claude", ".claude/settings.json", "PreToolUse", ""},
		{"claude", ".claude/settings.json", "PostToolUse", "AskUserQuestion"},
		{"claude", ".claude/settings.json", "PostToolBatch", ""},
		{"claude", ".claude/settings.json", "Notification", "permission_prompt|elicitation_dialog"},
		{"claude", ".claude/settings.json", "PostToolUseFailure", ""},
		{"codex", ".codex/hooks.json", "PreModelRequest", ""},
		{"codex", ".codex/hooks.json", "PreCompact", "manual"},
		{"codex", ".codex/hooks.json", "PostCompact", "manual"},
		{"codex", ".codex/hooks.json", "PreToolUse", "request_user_input"},
		{"codex", ".codex/hooks.json", "PostToolUse", "request_user_input"},
		{"codex", ".codex/hooks.json", "Interrupt", ""},
		{"claude", ".claude/settings.json", "StopFailure", ""},
	} {
		t.Run(tc.agent+"/"+tc.event, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			file := filepath.Join(home, tc.path)
			if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
				t.Fatal(err)
			}
			args := " hook " + tc.agent + " " + tc.event
			audit := "company-audit hook --event " + tc.event
			fixture := fmt.Sprintf(`{"hooks":{%q:[{"matcher":"Bash","hooks":[
				{"type":"command","command":%q},{"type":"command","command":%q}]}]}}`,
				tc.event, audit, "'/old install/atc'"+args)
			if err := os.WriteFile(file, []byte(fixture), 0600); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if _, err := hooks.SetupAll("/new install/atc", false); err != nil {
					t.Fatal(err)
				}
			}
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var installed struct {
				Hooks map[string][]struct {
					Matcher string
					Hooks   []struct{ Command string }
				}
			}
			if err := json.Unmarshal(b, &installed); err != nil {
				t.Fatal(err)
			}
			commands := make(map[string][]string)
			for _, group := range installed.Hooks[tc.event] {
				for _, h := range group.Hooks {
					commands[group.Matcher] = append(commands[group.Matcher], h.Command)
				}
			}
			want := map[string][]string{"Bash": {audit}, tc.matcher: {"'/new install/atc'" + args}}
			if !reflect.DeepEqual(commands, want) {
				t.Fatalf("installed %s commands by matcher: got %v, want %v", tc.event, commands, want)
			}
		})
	}
}

func TestSetupAllIdempotentAndShellSafeAcrossAgents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// Pre-populate unrelated settings/hooks in all three configs to ensure non-destructive updates.
	claudePath := filepath.Join(home, ".claude", "settings.json")
	codexPath := filepath.Join(home, ".codex", "hooks.json")
	agyPath := filepath.Join(home, ".gemini", "config", "hooks.json")
	for path, content := range map[string]string{
		claudePath: `{"theme":"dark","hooks":{"Stop":[{"hooks":[{"type":"command","command":"local-notifier stop"}]}]}}`,
		codexPath:  `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"\"/old/atc\" hook codex Stop"}]}]}}`,
		agyPath:    `{"other-plugin":{"enabled":true}}`,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	specialBin := "/opt/ATC (beta) $1 & 'dev'/atc"

	// 1. Dry run reports would-update for every target without modifying files on disk.
	dryReports, err := hooks.SetupAll(specialBin, true)
	if err != nil {
		t.Fatalf("SetupAll dryRun: %v", err)
	}
	if len(dryReports) != 3 {
		t.Fatalf("expected 3 setup reports, got %d", len(dryReports))
	}
	for _, rep := range dryReports {
		if rep.Status != "would-update" {
			t.Fatalf("dryRun %s: got status=%q (%s), want would-update", rep.Target, rep.Status, rep.Details)
		}
	}

	// 2. Real install reports installed for every target.
	installReports, err := hooks.SetupAll(specialBin, false)
	if err != nil {
		t.Fatalf("SetupAll install: %v", err)
	}
	for _, rep := range installReports {
		if rep.Status != "installed" {
			t.Fatalf("install %s: got status=%q (%s), want installed", rep.Target, rep.Status, rep.Details)
		}
	}

	// 3. Re-running SetupAll must converge cleanly to up-to-date for all targets.
	repeatReports, err := hooks.SetupAll(specialBin, false)
	if err != nil {
		t.Fatalf("SetupAll repeat: %v", err)
	}
	for _, rep := range repeatReports {
		if rep.Status != "up-to-date" {
			t.Fatalf("repeat %s: got status=%q (%s), want up-to-date", rep.Target, rep.Status, rep.Details)
		}
	}

	readStop := func(path string) (string, []string) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			Theme string
			Hooks map[string][]struct{ Hooks []struct{ Command string } }
		}
		if err := json.Unmarshal(b, &cfg); err != nil {
			t.Fatal(err)
		}
		var cmds []string
		for _, g := range cfg.Hooks["Stop"] {
			for _, h := range g.Hooks {
				cmds = append(cmds, h.Command)
			}
		}
		return cfg.Theme, cmds
	}

	// Codex upgrades the legacy entry in place; Claude keeps its theme and
	// sibling hook. Neither JSON formatting nor command order matters.
	_, codex := readStop(codexPath)
	if len(codex) != 1 {
		t.Fatalf("expected one upgraded Codex Stop command, got %v", codex)
	}
	theme, claude := readStop(claudePath)
	i := slices.Index(claude, "local-notifier stop")
	if theme != "dark" || len(claude) != 2 || i < 0 {
		t.Fatalf("Claude theme/Stop commands: %q, %v", theme, claude)
	}

	// 6. Verify AGY preserved sibling plugin and generated POSIX-shell-safe commands (no $1 expansion).
	agyRaw, err := os.ReadFile(agyPath)
	if err != nil {
		t.Fatal(err)
	}
	var agyCfg map[string]any
	if err := json.Unmarshal(agyRaw, &agyCfg); err != nil {
		t.Fatal(err)
	}
	if _, ok := agyCfg["other-plugin"]; !ok {
		t.Fatalf("agy config lost sibling plugin:\n%s", agyRaw)
	}
	atcSpec, _ := agyCfg["atc"].(map[string]any)
	preInv, _ := atcSpec["PreInvocation"].([]any)
	firstHandler, _ := preInv[0].(map[string]any)
	agyCmd, _ := firstHandler["command"].(string)

	for _, cmdStr := range []string{claude[1-i], codex[0], agyCmd} {
		// Parse the exact command string under /bin/sh to verify no shell metacharacter or $1 expansion occurs.
		check := exec.Command("/bin/sh", "-c", "set -- EXPANDED; set -- "+cmdStr+"; printf '%s' \"$1\"")
		out, err := check.CombinedOutput()
		if err != nil {
			t.Fatalf("shell parse failed for %q: %v (%s)", cmdStr, err, out)
		}
		if string(out) != specialBin {
			t.Fatalf("shell parsed binary path %q from %q, want %q", string(out), cmdStr, specialBin)
		}
	}
}

func TestSetupAllRefusesToOverwriteMalformedJSON(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	targets := map[string]string{
		"claude": filepath.Join(home, ".claude", "settings.json"),
		"codex":  filepath.Join(home, ".codex", "hooks.json"),
		"agy":    filepath.Join(home, ".gemini", "config", "hooks.json"),
	}
	const broken = `{"hooks": { invalid json`
	for _, path := range targets {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(broken), 0600); err != nil {
			t.Fatal(err)
		}
	}

	reports, err := hooks.SetupAll("/usr/local/bin/atc", false)
	if err != nil {
		t.Fatalf("SetupAll: %v", err)
	}
	for _, rep := range reports {
		if rep.Status != "error" {
			t.Fatalf("expected error status on malformed JSON for %s, got %q (%s)", rep.Target, rep.Status, rep.Details)
		}
		data, err := os.ReadFile(targets[rep.Target])
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != broken {
			t.Fatalf("malformed config for %s was overwritten:\n%s", rep.Target, data)
		}
	}
}
