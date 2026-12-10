package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/qixuan/atc/internal/state"
)

func TestAgyStatusLineReplay(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "atc")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	payload := ` {"extra":"` + strings.Repeat("x", 2<<20) + "\"}\n\n"
	for _, tc := range []struct{ name, id, stateRoot string }{
		{"standalone", "", filepath.Join(root, "unused")},
		{"oversize observation", "card", root},
		{"unavailable store", "card", bin}, // a file, not a directory
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", tc.stateRoot)
			t.Setenv("ATC_SESSION_ID", tc.id)
			cmd := exec.CommandContext(t.Context(), bin, "agy-statusline", "render", "cat")
			cmd.Stdin = strings.NewReader(payload)
			if out, err := cmd.CombinedOutput(); err != nil || string(out) != payload {
				t.Fatalf("renderer received %d of %d expected bytes, err=%v", len(out), len(payload), err)
			}
			if tc.id == "" {
				if _, err := os.Stat(tc.stateRoot); !os.IsNotExist(err) {
					t.Fatalf("standalone callback touched state: %v", err)
				}
			}
		})
	}
	// agy cancels a slow run by killing the command it launched. It must
	// target the renderer itself, not leave that renderer behind an ATC parent.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "agy-statusline", "render", `printf '%d\n' "$$"; exec sleep 30`)
	cmd.Env = append(os.Environ(), "ATC_SESSION_ID=")
	r, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	var pid string
	if _, err := fmt.Fscanln(r, &pid); err != nil || pid != strconv.Itoa(cmd.Process.Pid) {
		t.Fatalf("timeout would target PID %d, not renderer %q: %v", cmd.Process.Pid, pid, err)
	}
}

// Inspect argv as delivered to an interactive CLI in a real zmx session, and
// run the actual statusLine command the way agy does: sh -c with JSON on stdin.
func TestAgyStatusLineLaunch(t *testing.T) {
	if _, err := exec.LookPath("zmx"); err != nil {
		t.Skip("requires zmx")
	}
	root, err := os.MkdirTemp("/tmp", "agy-atc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	bin := filepath.Join(root, "atc's bin", "atc")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(filepath.Dir(bin), "agy"), `#!/bin/sh
: > "$HOME/argv"
for arg do printf '%s\0' "$arg" >> "$HOME/argv"; done
printf 'captured-argv\n'
read -r _
`)
	t.Setenv("PATH", filepath.Dir(bin)+":"+os.Getenv("PATH"))
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("TERM", "screen-256color") // PTY, not an emulator that answers OSC queries
	for _, env := range []string{"ANTIGRAVITY_APP_DATA_DIR", "ANTIGRAVITY_GEMINI_DIR", "ANTIGRAVITY_CONFIG_REL_DIR"} {
		t.Setenv(env, "")
	}
	const renderer = `~/status-line 'two words' "$(pwd -P)"`
	custom, err := json.Marshal(map[string]any{"other": "unrelated setting", "statusLine": map[string]any{
		"type": "command", "command": renderer, "padding": 3, "stack_with_default": false, "future_option": "keep",
	}})
	if err != nil {
		t.Fatal(err)
	}
	const resumeID = "conversation'with quote"
	for i, tc := range []struct {
		name, launch, settings string
		args                   []string
		wrap, resume, nonAgy   bool
	}{
		{name: "built-in", launch: "agy", wrap: true},
		{name: "resume custom", launch: "agy --effort high", settings: string([]byte{239, 187, 191}) + string(custom), args: []string{"--effort", "high", "--resume", resumeID}, wrap: true, resume: true},
		{name: "disabled renderer", launch: "agy", settings: `{"statusLine":{"enabled":false,"command":"printf unexpected"}}`, wrap: true},
		{name: "explicit override", launch: `agy --settings '{"user":true}'`, args: []string{"--settings", `{"user":true}`}},
		{name: "compound command", launch: `agy --model example && true`, args: []string{"--model", "example"}},
		{name: "print mode", launch: `agy -p prompt`, args: []string{"-p", "prompt"}},
		{name: "non-agy card", launch: "agy", nonAgy: true},
		{name: "malformed settings", launch: "agy", settings: `{`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := filepath.Join(root, fmt.Sprintf("home %d", i))
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", home)
			t.Setenv("XDG_STATE_HOME", home)
			cleanTestZmx(t, home)
			project := filepath.Join(home, "workspace")
			// A file in the repository must not be promoted to a trusted command.
			const configRel = ".gemini/antigravity-cli/settings.json"
			write(filepath.Join(project, configRel), `{"statusLine":{"command":"printf untrusted"}}`)
			global := filepath.Join(home, configRel)
			if tc.settings != "" {
				write(global, tc.settings)
			}
			agent, key := "agy", "3"
			if tc.nonAgy {
				agent, key = "claude", "1"
			}
			write(filepath.Join(home, "atc", "config.toml"), fmt.Sprintf("[agents]\n%s = %q\n[[sectors]]\nname = 'agy-ws'\npath = %q\n", agent, tc.launch, project))
			const cardID = "offline"
			if tc.resume {
				store, err := state.NewStore(filepath.Join(home, "atc", "zmx-sessions"))
				if err != nil {
					t.Fatal(err)
				}
				if err := store.Save(state.Session{ID: cardID, Agent: agent, AgentSessionID: resumeID, Sector: "agy-ws", Cwd: project, Title: "Resume me"}); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			p := startTestBoard(t, ctx, bin)
			p.expect("quit")
			if tc.resume {
				p.key("\r")
			} else {
				p.key("n")
				p.expect("New agent")
				p.key(key)
			}
			p.expect("captured-argv")
			captured, err := os.ReadFile(filepath.Join(home, "argv"))
			if err != nil {
				t.Fatal(err)
			}
			var args []string
			if len(captured) > 0 {
				args = strings.Split(strings.TrimSuffix(string(captured), "\x00"), "\x00")
			}
			if tc.wrap {
				if n := len(tc.args); len(args) != n+2 || !slices.Equal(args[:n], tc.args) || args[n] != "--settings" {
					t.Fatalf("expected original args and one --settings override, got %q", args)
				}
				var override map[string]map[string]any
				if json.Unmarshal([]byte(args[len(args)-1]), &override) != nil || len(override) != 1 || override["statusLine"]["type"] != "command" {
					t.Fatalf("not a statusLine-only override: %s", args[len(args)-1])
				}
				line := override["statusLine"]
				callback := line["command"].(string)
				if tc.resume {
					if line["padding"] != 3.0 || line["stack_with_default"] != false || line["future_option"] != "keep" {
						t.Fatalf("lost renderer settings: %v", line)
					}
					// Check what the renderer sees at the moment it starts, before it
					// reads any input, not just the state after both commands exit.
					write(filepath.Join(home, "status-line"), `#!/bin/sh
printf '%s:' "$1"
case "$(atc ls)" in *working*) printf 'working:' ;; *idle*) printf 'idle:' ;; esac
printf '%s\n' "$2"
cat
printf '\n\033[34msecond line\033[m\n'
exit 23
`)
					t.Setenv("ATC_SESSION_ID", cardID)
					hook := exec.CommandContext(ctx, bin, "hook", "agy", "PreInvocation")
					hook.Stdin = strings.NewReader(`{"conversationId":"conversation'with quote","invocationNum":1}`)
					if out, err := hook.CombinedOutput(); err != nil {
						t.Fatalf("hook: %v: %s", err, out)
					}
					for _, st := range []string{"working", "idle"} {
						payload := "  {\n\"agent_state\":\"" + st + "\",\"conversation_id\":\"" + resumeID + "\"}\n\n"
						cmd := exec.CommandContext(ctx, "/bin/sh", "-c", callback)
						cmd.Dir, cmd.Stdin = project, strings.NewReader(payload)
						out, err := cmd.CombinedOutput()
						physical, _ := filepath.EvalSymlinks(project)
						want := "two words:" + st + ":" + physical + "\n" + payload + "\n\x1b[34msecond line\x1b[m\n"
						if err == nil || cmd.ProcessState.ExitCode() != 23 || string(out) != want {
							t.Fatalf("%s: got %q (%v), want %q and exit 23", st, out, err, want)
						}
					}
				} else {
					if line["stack_with_default"] != true || line["enabled"] == false {
						t.Fatalf("didn't retain agy's built-in hints: %v", line)
					}
					cmd := exec.CommandContext(ctx, "/bin/sh", "-c", callback)
					cmd.Dir, cmd.Stdin = project, strings.NewReader(`{}`)
					if out, err := cmd.CombinedOutput(); err != nil || len(out) != 0 {
						t.Fatalf("unexpected built-in overlay output: %q (%v)", out, err)
					}
				}
			} else if !slices.Equal(args, tc.args) {
				t.Fatalf("changed a custom launch: got %q, want %q", args, tc.args)
			}
			if after, err := os.ReadFile(global); !bytes.Equal(after, []byte(tc.settings)) || (tc.settings == "" && !os.IsNotExist(err)) {
				t.Fatalf("global settings changed: %q (%v)", after, err)
			}
			p.key("\r")
			p.expect("0 agents")
			p.quit()
		})
	}
}
