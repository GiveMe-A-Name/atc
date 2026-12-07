package main_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"

	"github.com/qixuan/atc/internal/state"
)

// Exercise the normal CLI and the terminal handoff, including input after
// reattachment. A small interactive program stands in for the AI CLI.
func TestZmxTerminalRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("zmx"); err != nil {
		t.Skip("requires zmx")
	}
	// macOS has a 104-byte limit for Unix socket paths.
	root, err := os.MkdirTemp("/tmp", "atc-pty-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	stateRoot := filepath.Join(root, strings.Repeat("long-state-", 9))
	t.Setenv("XDG_STATE_HOME", stateRoot)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("SHELL", "/bin/sh")
	conf := filepath.Join(root, "atc")
	if err := os.Mkdir(conf, 0700); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "test project")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf("[agents]\nclaude='./agent'\n[agent_env.claude]\nROUNDTRIP='value with spaces'\n[[sectors]]\nname='pty-workspace'\npath=%q\n", project)
	if err := os.WriteFile(filepath.Join(conf, "config.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	const agent = `#!/bin/sh
echo "$$" >> starts
printf %s "$ZMX_DIR" > socket-dir
# Model a CLI that sanitizes hook environments. Its PID still belongs to the PTY.
echo '{"prompt":"Test hook ownership"}' | env -u ATC_SESSION_ID -u ZMX_SESSION atc hook claude UserPromptSubmit
printf 'AGENT-ONLINE:%s\n' "$ROUNDTRIP"
while read -r line; do printf 'AGENT-REPLY:%s:%s\n' "$line" "$$"; done
`
	if err := os.WriteFile(filepath.Join(project, "agent"), []byte(agent), 0700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin", "atc")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	// Establish ownership before spawning a daemon; cleanup also runs if startup fails.
	digest := sha256.Sum256([]byte(filepath.Join(stateRoot, "atc", "zmx-sessions")))
	expectedDir := fmt.Sprintf("/tmp/atc-zmx-%d-%x", os.Getuid(), digest[:12])
	if _, err := os.Lstat(expectedDir); !os.IsNotExist(err) {
		t.Fatalf("expected unused test namespace at %s (%v)", expectedDir, err)
	}
	defer func() {
		if _, err := os.Lstat(expectedDir); os.IsNotExist(err) {
			return
		}
		cleanupCtx, done := context.WithTimeout(context.Background(), 3*time.Second)
		defer done()
		kill := exec.CommandContext(cleanupCtx, "zmx", "kill", "atc-*")
		kill.Env = append(os.Environ(), "ZMX_DIR="+expectedDir, "ZMX_SESSION_PREFIX=")
		_ = kill.Run()
		os.RemoveAll(expectedDir)
	}()

	cmd := exec.CommandContext(ctx, bin)
	tty, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 35, Cols: 140})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { tty.Close(); cancel(); cmd.Wait() }()
	chunks := make(chan string, 16)
	go func() {
		defer close(chunks)
		var b [4096]byte
		for {
			n, err := tty.Read(b[:])
			if n > 0 {
				select {
				case chunks <- string(b[:n]):
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	var screen bytes.Buffer
	expect := func(want string) {
		t.Helper()
		for !strings.Contains(screen.String(), want) {
			select {
			case chunk, ok := <-chunks:
				if !ok {
					t.Fatalf("terminal closed waiting for %q: %s", want, screen.String())
				}
				screen.WriteString(chunk)
			case <-ctx.Done():
				t.Fatalf("waiting for %q: %s", want, screen.String())
			}
		}
		screen.Reset()
	}
	key := func(keys string) {
		t.Helper()
		if _, err := tty.WriteString(keys); err != nil {
			t.Fatal(err)
		}
	}
	expect("pty-workspace")
	key("n")
	expect("New agent")
	key("1")
	expect("AGENT-ONLINE:value with spaces")
	started, err := os.ReadFile(filepath.Join(project, "starts"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(project, "socket-dir"))
	if err != nil {
		t.Fatal(err)
	}
	socketDir := string(raw)
	if socketDir != expectedDir {
		t.Fatalf("unexpected socket directory %q", socketDir)
	}
	// Two unresponsive siblings exhaust a global zmx list's probe budget.
	// They must not prevent reattaching to or closing this healthy session.
	var listeners []net.Listener
	for _, name := range []string{"atc-unresponsive-a", "atc-unresponsive-b"} {
		l, err := net.Listen("unix", filepath.Join(socketDir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		listeners = append(listeners, l)
	}
	key("\x1c")
	expect("Test hook ownership")
	// A single Enter reattaches to the selected card after detach.
	key("\r")
	expect("AGENT-ONLINE:value with spaces")
	key("hello\r")
	expect("AGENT-REPLY:hello:" + strings.TrimSpace(string(started)))
	key("\x1c")
	expect("Test hook ownership")
	key("d")
	expect("End session?")
	key("y")
	// A confirmed close removes both the record and its live session.
	records := filepath.Join(stateRoot, "atc", "zmx-sessions", "*.json")
	for {
		files, err := filepath.Glob(records)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("session still tracked after close")
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, l := range listeners {
		l.Close()
	}
	probe := exec.CommandContext(ctx, "zmx", "list", "--short")
	probe.Env = append(os.Environ(), "ZMX_DIR="+socketDir, "ZMX_SESSION_PREFIX=")
	if out, err := probe.Output(); err != nil || len(out) != 0 {
		t.Fatalf("zmx sessions after close: %s (%v)", out, err)
	}
	key("q")
}

// Use a real interactive shell. Each probe takes a new tag: neither local
// terminal echo nor zmx's replay of a previous visit can answer it.
func configureTestShell(t *testing.T, root string) {
	t.Helper()
	const profile = `PS1='test-sh> '
unset saved
probe() {
  job=
  jobs -p > "$ATC_TEST_JOBS"
  if read -r job < "$ATC_TEST_JOBS"; then kill -0 "$job" || job=dead; fi
  printf 'probe-%s|%s|%s|%s|%s|%s|%s|%s|done-%s\n' "$1" "$$" "$(pwd -P)" "$saved" "$job" "$ATC_SECTOR" "$ATC_SESSION_ID" "$ATC_AGENT" "$1"
}
`
	path := filepath.Join(root, "profile")
	if err := os.WriteFile(path, []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("ENV", path)
	t.Setenv("BASH_ENV", "")
	t.Setenv("HISTFILE", os.DevNull)
	t.Setenv("INPUTRC", os.DevNull)
	t.Setenv("ATC_TEST_JOBS", filepath.Join(root, "jobs"))
	t.Setenv("ATC_SESSION_ID", "stale-session")
	t.Setenv("ATC_AGENT", "stale-agent")
}

// The test owns the entire namespace below its short, freshly created XDG
// state directory. Never invoke zmx cleanup against the developer's namespace.
func cleanTestZmx(t *testing.T, stateRoot string) {
	t.Helper()
	dir := filepath.Join(stateRoot, "atc", "zmx-sessions", "sockets")
	t.Setenv("ZMX_DIR", dir)
	t.Setenv("ZMX_SESSION", "")
	t.Setenv("ZMX_SESSION_PREFIX", "")
	t.Cleanup(func() {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "zmx", "list", "--short").Output()
		if err != nil {
			t.Errorf("list test zmx sessions for cleanup: %v", err)
			return
		}
		if names := strings.Fields(string(out)); len(names) > 0 {
			if out, err := exec.CommandContext(ctx, "zmx", append([]string{"kill"}, names...)...).CombinedOutput(); err != nil {
				t.Errorf("clean up test zmx sessions: %s (%v)", out, err)
			}
		}
	})
}

type testBoard struct {
	t      *testing.T
	ctx    context.Context
	cmd    *exec.Cmd
	tty    *os.File
	chunks chan string
}

func startTestBoard(t *testing.T, ctx context.Context, bin string) *testBoard {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, bin)
	tty, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 35, Cols: 140})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	p := &testBoard{t, ctx, cmd, tty, make(chan string, 16)}
	t.Cleanup(func() {
		cancel()
		tty.Close()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	})
	go func() {
		defer close(p.chunks)
		var b [4096]byte
		for {
			n, err := tty.Read(b[:])
			if n > 0 {
				select {
				case p.chunks <- string(b[:n]):
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return p
}

func (p *testBoard) expect(want string) string {
	p.t.Helper()
	var screen strings.Builder
	for {
		select {
		case chunk, ok := <-p.chunks:
			if !ok {
				p.t.Fatalf("terminal closed waiting for %q: %s", want, ansi.Strip(screen.String()))
			}
			screen.WriteString(chunk)
			// Adjacent visible characters may have different terminal styles.
			if strings.Contains(ansi.Strip(screen.String()), want) {
				return screen.String()
			}
		case <-p.ctx.Done():
			p.t.Fatalf("waiting for %q: %s", want, ansi.Strip(screen.String()))
		}
	}
}

func (p *testBoard) key(keys string) {
	p.t.Helper()
	if _, err := p.tty.WriteString(keys); err != nil {
		p.t.Fatal(err)
	}
}

func (p *testBoard) quit() {
	p.t.Helper()
	p.key("q")
	if err := p.cmd.Wait(); err != nil {
		p.t.Fatalf("quitting ATC: %v", err)
	}
}

type shellState struct{ pid, cwd, value, job string }

func (p *testBoard) probe(tag, sector string) shellState {
	p.t.Helper()
	p.key("probe " + tag + "\r")
	text := ansi.Strip(p.expect("done-" + tag))
	_, response, _ := strings.Cut(text, "probe-"+tag+"|")
	response, _, _ = strings.Cut(response, "|done-"+tag)
	f := strings.Split(response, "|")
	if len(f) != 7 || (sector != "" && f[4] != sector) || f[5] != "" || f[6] != "" {
		p.t.Fatalf("bad shell response or leaked agent identity for %s: %q", tag, text)
	}
	if pid, err := strconv.Atoi(f[0]); err != nil || pid <= 1 {
		p.t.Fatalf("invalid shell PID: %q", f[0])
	}
	return shellState{f[0], f[1], f[2], f[3]}
}

func TestWorkspaceShellRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("zmx"); err != nil {
		t.Skip("requires zmx")
	}
	root, err := os.MkdirTemp("/tmp", "ws-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	stateRoot := filepath.Join(root, "state")
	t.Setenv("XDG_STATE_HOME", stateRoot)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("TERM", "xterm-256color")
	cleanTestZmx(t, stateRoot)
	configureTestShell(t, root)
	root, err = filepath.EvalSymlinks(root) // compare with the shell's pwd -P
	if err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(root, "first", "test workspace")
	second := filepath.Join(root, "second", "test workspace")
	conf := filepath.Join(root, "atc")
	for _, dir := range []string{conf, filepath.Join(first, "nested"), second} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	config := fmt.Sprintf("[[sectors]]\nname='first'\npath=%q\n[[sectors]]\nname='second'\npath=%q\n", first, second)
	if err := os.WriteFile(filepath.Join(conf, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin", "atc")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	const legacy, kitty, xterm = "\x1f", "\x1b[47;5u", "\x1b[27;197;47~"
	p := startTestBoard(t, ctx, bin)
	p.expect("quit")
	p.key(legacy)
	if banner := p.expect("test-sh> "); !strings.Contains(banner, "[atc: first] Ctrl+/ to return") {
		t.Fatalf("missing shell return hint: %q", banner)
	}
	initial := p.probe("initial", "first")
	if initial.cwd != first || initial.value != "" || initial.job != "" {
		t.Fatalf("unexpected new shell: %+v", initial)
	}
	p.key("cd nested; saved=kept; sleep 60 &\r")
	kept := p.probe("prepared", "first")
	if job, err := strconv.Atoi(kept.job); err != nil || job <= 1 || kept.pid != initial.pid || kept.cwd != filepath.Join(first, "nested") || kept.value != "kept" {
		t.Fatalf("expected unexported variable, changed directory and live background job: %+v", kept)
	}
	p.key(kitty)
	if board := p.expect("quit"); !strings.Contains(board, "0 agents") {
		t.Fatalf("workspace shell appeared on board: %q", board)
	}
	p.key("2")
	p.expect("▸ second")
	p.key(xterm)
	p.expect("test-sh> ")
	other := p.probe("other", "second")
	if other.pid == kept.pid || other.cwd != second || other.value != "" || other.job != "" {
		t.Fatalf("second workspace shared first shell state: %+v", other)
	}
	p.key(legacy)
	p.expect("quit")
	p.key("1")
	p.expect("▸ first")
	p.key(kitty)
	p.expect("test-sh> ")
	if got := p.probe("again", "first"); got != kept {
		t.Fatalf("after workspace switch: got %+v, want %+v", got, kept)
	}
	// With ISIG enabled the foreground job, not ATC or zmx, owns VQUIT.
	p.key(`sh -c 'trap "echo received-QUIT; exit 0" QUIT; echo waiting-$1; read line' sh for-QUIT` + "\r")
	p.expect("waiting-for-QUIT")
	p.key("\x1c")
	p.expect("received-QUIT")
	if got := p.probe("after-quit", "first"); got != kept {
		t.Fatalf("foreground SIGQUIT disturbed the workspace shell: got %+v, want %+v", got, kept)
	}
	p.key(legacy)
	p.expect("quit")
	p.quit()

	if out, err := exec.CommandContext(ctx, bin, "ls").CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "no active ATC sessions" {
		t.Fatalf("atc ls with two detached workspace shells: %s (%v)", out, err)
	}
	if records, err := filepath.Glob(filepath.Join(stateRoot, "atc", "zmx-sessions", "*.json")); err != nil || len(records) != 0 {
		t.Fatalf("workspace shells left agent records: %v (%v)", records, err)
	}
	// The display name changes while ATC is stopped; the root stays the same.
	renamed := strings.Replace(config, "name='first'", "name='renamed'", 1)
	if err := os.WriteFile(filepath.Join(conf, "config.toml"), []byte(renamed), 0o600); err != nil {
		t.Fatal(err)
	}
	p = startTestBoard(t, ctx, bin)
	p.expect("renamed")
	// Even a new board (empty name cache) must not strand the live shell.
	p.key("D")
	p.expect("exit the workspace shell")
	if out, err := exec.CommandContext(ctx, bin, "rm", "renamed").CombinedOutput(); err == nil || !strings.Contains(string(out), "exit the workspace shell") {
		t.Fatalf("removing a workspace with a detached shell: %s (%v)", out, err)
	}
	p.key(legacy)
	p.expect("test-sh> ")
	if got := p.probe("restarted", ""); got != kept {
		t.Fatalf("after restarting ATC: got %+v, want %+v", got, kept)
	}
	// Reap the job so the shell has no warning about running jobs on exit.
	p.key("kill %1; wait; exit 7\r")
	if board := p.expect("quit"); strings.Contains(board, "exit status") {
		t.Fatalf("non-zero shell exit treated as a board error: %q", board)
	}
	p.key(legacy)
	p.expect("test-sh> ")
	fresh := p.probe("after-exit", "renamed")
	if fresh.pid == kept.pid || fresh.cwd != first || fresh.value != "" || fresh.job != "" {
		t.Fatalf("exit did not give a fresh shell: %+v", fresh)
	}
	p.key("\x04") // Actual terminal EOF on an empty shell command line.
	p.expect("quit")
	p.key(legacy)
	p.expect("test-sh> ")
	afterEOF := p.probe("after-eof", "renamed")
	if afterEOF.pid == fresh.pid || afterEOF.cwd != first || afterEOF.value != "" || afterEOF.job != "" {
		t.Fatalf("EOF did not give a fresh shell: %+v", afterEOF)
	}
	p.key("exit\r")
	p.expect("quit")
	p.quit()
	if out, err := exec.CommandContext(ctx, bin, "rm", "renamed").CombinedOutput(); err != nil {
		t.Fatalf("removing the workspace after shell exit: %s (%v)", out, err)
	}
}

// Board and attached-agent shortcuts share a workspace shell but return to
// different origins. Also verify Ctrl+; inspection, live hook updates, and
// draft recovery in the presence of a completed sibling.
func TestAgentSessionShortcutRoundTrips(t *testing.T) {
	if _, err := exec.LookPath("zmx"); err != nil {
		t.Skip("requires zmx")
	}
	root, err := os.MkdirTemp("/tmp", "as-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })

	stateRoot := filepath.Join(root, "state")
	t.Setenv("XDG_STATE_HOME", stateRoot)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("TERM", "xterm-256color")

	conf := filepath.Join(root, "atc")
	if err := os.Mkdir(conf, 0o700); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "agent ws")
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}
	realProject, err := filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatal(err)
	}

	const agent = `#!/bin/sh
echo "$$" > agent.pid
printf %s "$ZMX_SESSION" > agent.zmx
printf 'AGENT-UP:%s\n' "$$"
while IFS= read -r line; do
  if [ "$line" = "bye" ]; then
    exit 0
  fi
  printf 'AGENT-ECHO:%s:%s\n' "$line" "$$"
done
`
	if err := os.WriteFile(filepath.Join(project, "agent"), []byte(agent), 0o700); err != nil {
		t.Fatal(err)
	}

	configureTestShell(t, root)
	cleanTestZmx(t, stateRoot)

	cfgBody := fmt.Sprintf("[agents]\nclaude = './agent'\n[[sectors]]\nname = %q\npath = %q\n", "agent-ws", project)
	for _, sector := range []string{"tools", "docs", "empty"} {
		cfgBody += fmt.Sprintf("[[sectors]]\nname = %q\npath = %q\n", sector, project)
	}
	if err := os.WriteFile(filepath.Join(conf, "config.toml"), []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	bin := filepath.Join(root, "bin", "atc")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	p := startTestBoard(t, ctx, bin)
	expect, key, tty := p.expect, p.key, p.tty

	expect("quit")
	key("\x1f")
	expect("test-sh> ")
	key("saved=from-board\r")
	fromBoard := p.probe("board-origin", "agent-ws")
	if fromBoard.cwd != realProject || fromBoard.value != "from-board" {
		t.Fatalf("unexpected board shell: %+v", fromBoard)
	}
	key("\x1f")
	expect("quit")
	key("n")
	expect("New agent")
	key("1")
	expect("AGENT-UP:")

	pidBytes, err := os.ReadFile(filepath.Join(project, "agent.pid"))
	if err != nil {
		t.Fatal(err)
	}
	agentPID := strings.TrimSpace(string(pidBytes))

	// A draft stays in the agent, not the workspace shell. Ctrl+/ in
	// the shell must return to this exact agent without submitting it.
	key("agent-draft")
	expect("agent-draft")
	key("\x1f")
	expect("test-sh> ")
	if got := p.probe("inside-agent", "agent-ws"); got != fromBoard {
		t.Fatalf("agent did not open the board shell: got %+v, want %+v", got, fromBoard)
	}
	// A raw-mode job must receive the original bytes (including IME and key-up
	// events), but no synthetic Ctrl+backslash when Ctrl+/ hides this client.
	const nativeKeys = "\x1c\x1b[92;5u\x1b[92;5:2u\x1b[12289::92;5:3u\x1b[27;5;92~"
	key(fmt.Sprintf(`m=$(stty -g); stty raw -echo; printf 'raw-%%s\n' ready; dd bs=1 count=%d 2>/dev/null | od -An -v -tx1 | tr -d ' \n'; stty "$m"; echo :end-raw`+"\r", len(nativeKeys)))
	expect("raw-ready")
	key("\x1b[47;5u")
	expect("agent-draft")
	key("-after-toggle\r")
	expect("AGENT-ECHO:agent-draft-after-toggle:" + agentPID)

	key("\x1b[47;5u")
	expect("raw-ready")
	key(nativeKeys)
	expect(fmt.Sprintf("%x:end-raw", nativeKeys))
	if got := p.probe("agent-again", "agent-ws"); got != fromBoard {
		t.Fatalf("agent toggle restarted shell: got %+v, want %+v", got, fromBoard)
	}
	key("exit 1\r")
	expect("AGENT-UP:" + agentPID)
	key("after-exit\r")
	expect("AGENT-ECHO:after-exit:" + agentPID)

	// Split xterm modifyOtherKeys sequence also opens a fresh shell after exit.
	key("\x1b")
	key("[27;5;47~")
	expect("test-sh> ")
	fresh := p.probe("fresh-in-agent", "agent-ws")
	if fresh.pid == fromBoard.pid || fresh.value != "" || fresh.cwd != realProject {
		t.Fatalf("agent retained terminated shell: %+v", fresh)
	}
	key("\x04")
	expect("AGENT-UP:" + agentPID)
	key("after-eof\r")
	expect("AGENT-ECHO:after-eof:" + agentPID)

	// Inspect a completed sibling while editing a draft in the second session.
	records := filepath.Join(stateRoot, "atc", "zmx-sessions")
	store, err := state.NewStore(records)
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := store.LoadAll()
	if err != nil || len(sessions) != 1 {
		t.Fatalf("first session: %v, %v", sessions, err)
	}
	first := sessions[0].ID
	key("\x1c")
	expect("quit")
	key("n")
	expect("New agent")
	key("1")
	expect("AGENT-UP:")
	emitHook := func(name, payload string) {
		t.Helper()
		hook := exec.CommandContext(ctx, bin, "hook", "--session", first, "claude", name)
		hook.Stdin = strings.NewReader(payload)
		if out, err := hook.CombinedOutput(); err != nil {
			t.Fatalf("hook: %v: %s", err, out)
		}
	}
	// Hooks can arrive after attachment; opening the map must see them.
	emitHook("UserPromptSubmit", `{"prompt":"Fix token refresh race"}`)
	emitHook("Stop", `{"last_assistant_message":"Concurrent requests share one refresh."}`)
	// These sibling workspace records arrive after attachment. The map uses
	// the persisted snapshot and must keep the attached session pinned.
	for _, s := range []state.Session{
		{ID: "tools-1", Sector: "tools", Agent: "claude", Title: "⚠️⚠️⚠️⚠️⚠️⚠️ First tool"},
		{ID: "tools-2", Sector: "tools", Agent: "codex", Title: "Second tool"},
		{ID: "docs-1", Sector: "docs", Agent: "codex", Title: "Write guide"},
	} {
		if err := store.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	const mapKey = "\x1b[59;5u"
	const mapKeyMOK = "\x1b[27;5;59~"
	key("unfinished;")
	expect("unfinished;")
	key(mapKey)
	opened := ansi.Strip(expect("Esc/Ctrl+; close"))
	if !strings.Contains(opened, "▸[–]") {
		t.Fatalf("expected focus on current session: %q", opened)
	}
	if !strings.Contains(opened, "╭"+strings.Repeat("─", 61)+"╮") {
		t.Fatalf("expected a 63-column map including the border: %q", opened)
	}
	// From the second column, down preserves the column, then clamps to
	// the only session in docs. Empty workspaces are selectable as well.
	key("\x1b[B")
	if row := ansi.Strip(expect("Second tool")); !strings.Contains(row, "▸ tools") || !strings.Contains(row, "[–]") {
		t.Fatalf("workspace selection lost position: %q", row)
	}
	key("\x1b[B")
	expect("Write guide")
	key("\x1b[B")
	expect("No sessions")
	key("\r") // An empty workspace has no attach target.
	key("\x1b[A")
	expect("Write guide")
	key("\x1b[A")
	expect("First tool")
	key("\x1b[C")
	expect("Second tool")
	key("\x1b[A")
	expect("▸[–]")
	key("\x1b[D")
	inspected := ansi.Strip(expect("Concurrent requests share one refresh."))
	if !strings.Contains(inspected, "Esc/Ctrl+; close") {
		inspected += ansi.Strip(expect("Esc/Ctrl+; close"))
	}
	for _, want := range []string{"▸ ✓", "[–]", "✻", "Fix token refresh race", "claude · ready", "Updated now", project} {
		if !strings.Contains(inspected, want) {
			t.Fatalf("missing %q on inspection: %q", want, inspected)
		}
	}
	// Stay on the same marker while it starts work and receives a new result.
	emitHook("UserPromptSubmit", `{"prompt":"Fix token refresh race"}`)
	spinner := regexp.MustCompile(`▸ [⠋⠙⠸⠴⠦⠇]`)
	frame := spinner.FindString(ansi.Strip(expect("claude · working")))
	if frame == "" {
		t.Fatal("expected a working marker on the selected session")
	}
	next := spinner.FindString(ansi.Strip(expect("claude · working")))
	if next == "" || next == frame {
		t.Fatalf("working marker did not animate: %q then %q", frame, next)
	}
	emitHook("Stop", `{"last_assistant_message":"Verified under concurrent load."}`)
	expect("Verified under concurrent load.")
	key(mapKeyMOK)
	expect("unfinished;")
	key("-draft\r")
	expect("AGENT-ECHO:unfinished;-draft:")
	sibling, err := store.Load(first)
	if err != nil || sibling.SeenAfterComplete {
		t.Fatalf("inspection changed unread state: %+v, %v", sibling, err)
	}

	// Emoji with variation selectors occupy two screen cells. At this
	// width the title has to truncate and leave room for the status.
	if err := pty.Setsize(tty, &pty.Winsize{Rows: 12, Cols: 25}); err != nil {
		t.Fatal(err)
	}
	key(mapKeyMOK)
	narrow := ansi.Strip(expect("↑↓ ws"))
	if !strings.Contains(narrow, "╭"+strings.Repeat("─", 23)+"╮") {
		t.Fatalf("expected the map to fit 25 columns: %q", narrow)
	}
	key("\x1b[D")
	narrowDetail := ansi.Strip(expect("Updated now"))
	for _, want := range []string{"claude · ready", "Verified under", "agent ws"} {
		if !strings.Contains(narrowDetail, want) {
			t.Fatalf("narrow detail lost %q: %q", want, narrowDetail)
		}
	}
	key("\x1b[C")
	expect("▸[–]")
	key("\x1b[B")
	expect("codex · idle")
	key("\x1b[D")
	expect(" First t…")
	key("\x1b[27u") // Escape with Kitty disambiguation enabled.
	expect("AGENT-UP:")
	if err := pty.Setsize(tty, &pty.Winsize{Rows: 35, Cols: 140}); err != nil {
		t.Fatal(err)
	}
	key("ok\r")
	expect("AGENT-ECHO:ok:")

	// Switch to a live sibling and back without feeding Enter to either draft.
	secondPIDBytes, err := os.ReadFile(filepath.Join(project, "agent.pid"))
	if err != nil {
		t.Fatal(err)
	}
	secondPID := strings.TrimSpace(string(secondPIDBytes))
	key("kept")
	expect("kept")
	// Chinese IME Ctrl+; opens and closes the minimap, and Chinese IME Ctrl+\ detaches to the board.
	key("\x1b[65307;5u")
	expect("Esc/Ctrl+; close")
	key("\x1b[65307::59;5u")
	expect("kept")
	key("\x1b[12289;5u")
	expect("quit")
	key("\r")
	expect("kept")
	key(mapKey)
	expect("Enter switch")
	key("\x1b[B")
	expect("Second tool")
	key("\r")
	expect("Cannot attach") // Snapshot-only record has no live zmx process.
	key("\x1b[A")
	expect("▸[–]")
	key("\x1b[D")
	expect("Fix token refresh race")
	key("\r")
	expect("AGENT-UP:" + agentPID)
	key("in-first\r")
	expect("AGENT-ECHO:in-first:" + agentPID)
	key("\x1c")
	expect("quit")
	key("\r") // Board cursor follows the session we just detached from.
	expect("AGENT-UP:" + agentPID)
	key(mapKey)
	expect("Fix token refresh race")
	key("\x1b[C")
	expect("▸ –")
	key("\r")
	expect("kept")
	key("-draft\r")
	expect("AGENT-ECHO:kept-draft:" + secondPID)

	// If the originating agent exits while in the shell, Ctrl+/ must go
	// back to the board rather than opening an unrelated agent session.
	key("\x1f")
	expect("test-sh> ")
	p.probe("last-agent", "agent-ws")
	name, err := os.ReadFile(filepath.Join(project, "agent.zmx"))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(ctx, "zmx", "send", string(name), "bye\r").CombinedOutput(); err != nil {
		t.Fatalf("exit test agent: %v: %s", err, out)
	}
	for {
		out, err := exec.CommandContext(ctx, "zmx", "list", "--short").Output()
		if err != nil {
			t.Fatalf("waiting for test agent to exit: %v", err)
		}
		if !slices.Contains(strings.Fields(string(out)), string(name)) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	key("\x1f")
	after := expect("quit")
	if !strings.Contains(after, "Ctrl+/") || !strings.Contains(after, "shell") {
		t.Fatalf("expected normal Ctrl+/ shell hint on return to board, got: %q", after)
	}
	if strings.Contains(after, "not found") || strings.Contains(after, "exit status") {
		t.Fatalf("expected clean return to board when agent exited during shell, got: %q", after)
	}

	p.quit()
}

// Exercise reboot survival and lazy resume end-to-end with real zmx sessions:
//   - Session with captured AgentSessionID survives daemon loss (and stale socket files),
//     reappears in the same workspace degraded to idle, and lazily resumes on Enter with
//     the configured extra flags and agent_env.
//   - Empty session without AgentSessionID is pruned after daemon loss.
//   - Normal agent exit (exit 0) removes the session record automatically.
func TestRebootPersistenceAndLazyResumeRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("zmx"); err != nil {
		t.Skip("requires zmx")
	}
	root, err := os.MkdirTemp("/tmp", "atc-resume-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })

	stateRoot := filepath.Join(root, "state")
	t.Setenv("XDG_STATE_HOME", stateRoot)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("SHELL", "/bin/sh")

	conf := filepath.Join(root, "atc")
	if err := os.Mkdir(conf, 0o700); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "resume-ws")
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}

	// Fake agent logs its argv and custom env, emits a hook with session_id on fresh start,
	// and exits cleanly when told "bye".
	const agent = `#!/bin/sh
printf '%s|%s\n' "$*" "$CUSTOM_FLAG" >> invocations.log
if [ "$1" = "--extra-flag" ] && [ "$2" = "--resume" ]; then
  printf 'RESUMED:%s:%s:%s\n' "$1" "$3" "$CUSTOM_FLAG"
else
  echo '{"prompt":"Persist across reboot","session_id":"claude-real-id-42"}' | atc hook claude UserPromptSubmit
  printf 'FRESH:%s:%s\n' "$1" "$CUSTOM_FLAG"
fi
while IFS= read -r line; do
  if [ "$line" = "bye" ]; then
    exit 0
  fi
  printf 'ECHO:%s\n' "$line"
done
`
	if err := os.WriteFile(filepath.Join(project, "agent"), []byte(agent), 0o700); err != nil {
		t.Fatal(err)
	}

	cfgBody := fmt.Sprintf(
		"[agents]\nclaude = './agent --extra-flag'\n[agent_env.claude]\nCUSTOM_FLAG = 'preserved-env'\n[[sectors]]\nname = 'resume-ws'\npath = %q\n",
		project,
	)
	if err := os.WriteFile(filepath.Join(conf, "config.toml"), []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	bin := filepath.Join(root, "bin", "atc")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}

	socketDir := filepath.Join(stateRoot, "atc", "zmx-sessions", "sockets")
	defer func() {
		if _, err := os.Lstat(socketDir); os.IsNotExist(err) {
			return
		}
		cleanupCtx, done := context.WithTimeout(context.Background(), 3*time.Second)
		defer done()
		kill := exec.CommandContext(cleanupCtx, "zmx", "kill", "atc-*")
		kill.Env = append(os.Environ(), "ZMX_DIR="+socketDir, "ZMX_SESSION_PREFIX=")
		_ = kill.Run()
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	startTUI := func() (*exec.Cmd, *os.File, func(string) string, func(string), func()) {
		cmd := exec.CommandContext(ctx, bin)
		tty, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 35, Cols: 140})
		if err != nil {
			t.Fatal(err)
		}
		chunks := make(chan string, 16)
		go func() {
			defer close(chunks)
			var b [4096]byte
			for {
				n, err := tty.Read(b[:])
				if n > 0 {
					select {
					case chunks <- string(b[:n]):
					case <-ctx.Done():
						return
					}
				}
				if err != nil {
					return
				}
			}
		}()
		var screen bytes.Buffer
		expect := func(want string) string {
			t.Helper()
			for !strings.Contains(screen.String(), want) {
				select {
				case chunk, ok := <-chunks:
					if !ok {
						t.Fatalf("terminal closed waiting for %q: %s", want, screen.String())
					}
					screen.WriteString(chunk)
				case <-ctx.Done():
					t.Fatalf("waiting for %q: %s", want, screen.String())
				}
			}
			got := screen.String()
			screen.Reset()
			return got
		}
		key := func(keys string) {
			t.Helper()
			if _, err := tty.WriteString(keys); err != nil {
				t.Fatal(err)
			}
		}
		stop := func() {
			tty.Close()
			_ = cmd.Wait()
		}
		return cmd, tty, expect, key, stop
	}

	// 1. Spawn a Claude session, capture its AgentSessionID, detach, and quit ATC.
	_, _, expect, key, stop := startTUI()
	expect("resume-ws")
	key("n")
	expect("New agent")
	key("1")
	expect("FRESH:--extra-flag:preserved-env")
	key("\x1c")
	expect("Persist across reboot")
	key("q")
	stop()

	store, err := state.NewStore(filepath.Join(stateRoot, "atc", "zmx-sessions"))
	if err != nil {
		t.Fatal(err)
	}
	all, err := store.LoadAll()
	if err != nil || len(all) != 1 {
		t.Fatalf("expected 1 persisted session, got %+v (err=%v)", all, err)
	}
	sess := all[0]
	if sess.AgentSessionID != "claude-real-id-42" {
		t.Fatalf("expected captured AgentSessionID, got %+v", sess)
	}

	// Also add an older empty session without AgentSessionID to verify post-reboot cleanup.
	emptySess := state.Session{
		ID:        "empty001",
		Sector:    "resume-ws",
		Agent:     "codex",
		Title:     "Should vanish",
		Cwd:       project,
		CreatedAt: time.Now().Add(-time.Hour),
		UpdatedAt: time.Now().Add(-time.Hour),
	}
	emptySess.SetIdle()
	if err := store.Save(emptySess); err != nil {
		t.Fatal(err)
	}
	// Age the resumable session past the 5s startup grace window so reconcile runs on it.
	if _, err := store.Update(sess.ID, func(s *state.Session) {
		s.CreatedAt = time.Now().Add(-time.Hour)
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Simulate reboot: kill all zmx daemons and leave behind a stale Unix socket file
	//    (as happens on hard power loss when sockets live outside /tmp).
	killCmd := exec.CommandContext(ctx, "zmx", "kill", "atc-*")
	killCmd.Env = append(os.Environ(), "ZMX_DIR="+socketDir, "ZMX_SESSION_PREFIX=")
	if out, err := killCmd.CombinedOutput(); err != nil {
		t.Fatalf("zmx kill: %v: %s", err, out)
	}
	for {
		matches, _ := filepath.Glob(filepath.Join(socketDir, "atc-*"))
		if len(matches) == 0 {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("zmx socket did not disappear after kill")
		}
		time.Sleep(25 * time.Millisecond)
	}
	leaveStaleSocket := func(path string) {
		t.Helper()
		l, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		l.(*net.UnixListener).SetUnlinkOnClose(false)
		l.Close()
	}
	staleSock := filepath.Join(socketDir, "atc-"+sess.ID)
	leaveStaleSocket(staleSock)

	// `atc ls` should show the resumable session degraded to idle and omit the empty one.
	lsOut, err := exec.CommandContext(ctx, bin, "ls").CombinedOutput()
	if err != nil {
		t.Fatalf("atc ls: %v: %s", err, lsOut)
	}
	lsText := string(lsOut)
	if !strings.Contains(lsText, "Persist across reboot") || !strings.Contains(lsText, "idle") {
		t.Fatalf("expected resumable session as idle in `atc ls`, got:\n%s", lsText)
	}
	if strings.Contains(lsText, "Should vanish") {
		t.Fatalf("expected empty session omitted from `atc ls`, got:\n%s", lsText)
	}

	// Re-create stale socket (since `zmx list` inside `atc ls` cleaned the first one)
	// so we also exercise stale-socket handling directly inside the TUI.
	leaveStaleSocket(staleSock)

	// 3. Relaunch ATC: resumable session stays degraded to idle; empty session is pruned;
	//    no agent process is spawned until Enter (lazy resume).
	_, _, expect2, key2, stop2 := startTUI()
	expect2("Persist across reboot")
	var afterReconcile state.Session
	for {
		_, emptyErr := store.Load("empty001")
		cur, loadErr := store.Load(sess.ID)
		if os.IsNotExist(emptyErr) && loadErr == nil && cur.IsCleanIdle() {
			afterReconcile = cur
			break
		}
		if ctx.Err() != nil {
			t.Fatalf("reconcile did not finish after reboot: emptyErr=%v loadErr=%v cur=%+v", emptyErr, loadErr, cur)
		}
		time.Sleep(25 * time.Millisecond)
	}
	if afterReconcile.AgentSessionID != "claude-real-id-42" {
		t.Fatalf("expected AgentSessionID preserved, got %+v", afterReconcile)
	}
	// Verify lazy resume: still only 1 agent invocation so far.
	invBefore, err := os.ReadFile(filepath.Join(project, "invocations.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(strings.Split(strings.TrimSpace(string(invBefore)), "\n")) != 1 {
		t.Fatalf("expected lazy resume (no spawn before Enter), got invocations:\n%s", invBefore)
	}

	// 4. Press Enter on the initially selected card to resume with --extra-flag + --resume + env.
	key2("\r")
	expect2("RESUMED:--extra-flag:claude-real-id-42:preserved-env")
	key2("ping\r")
	expect2("ECHO:ping")

	// 5. Normal exit (`bye` -> exit 0) removes the session record automatically.
	key2("bye\r")
	expect2("0 agents")
	for {
		if _, err := store.Load(sess.ID); os.IsNotExist(err) {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("session record was not deleted after normal agent exit")
		}
		time.Sleep(25 * time.Millisecond)
	}
	key2("q")
	stop2()
}
