package tui_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"
	"golang.org/x/sys/unix"

	"github.com/qixuan/atc/internal/config"
	"github.com/qixuan/atc/internal/hooks"
	"github.com/qixuan/atc/internal/state"
	"github.com/qixuan/atc/internal/tui"
)

func TestOpenBoardsReceiveEveryAgentsCompletion(t *testing.T) {
	binDir := t.TempDir()
	atc := filepath.Join(binDir, "atc")
	if out, err := exec.Command("go", "build", "-o", atc, "../../cmd/atc").CombinedOutput(); err != nil {
		t.Fatalf("build ATC: %v: %s", err, out)
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("TERM", "screen-256color")
	// Keep session liveness independent of the user's zmx daemons.
	if err := os.WriteFile(filepath.Join(binDir, "zmx"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	cfg := config.Config{Sectors: []config.Sector{{Name: "active"}, {Name: "archive"}}}
	if err := config.Save(config.ConfigPath(), cfg); err != nil {
		t.Fatal(err)
	}
	store, err := state.NewStore(config.StateDir())
	if err != nil {
		t.Fatal(err)
	}
	add := func(id, agent, sector string) {
		t.Helper()
		if err := store.Save(state.Session{ID: id, Agent: agent, Sector: sector, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	agents := []string{"codex", "claude", "agy"}
	for _, agent := range agents {
		add(agent, agent, "active")
	}
	// On macOS the former file watcher needed a descriptor for each session.
	// Both dashboards must keep updating even with more sessions than descriptors.
	for i := range 80 {
		add(fmt.Sprintf("old-%d", i), "codex", "archive")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	hook := func(agent, event, payload string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, atc, "hook", "--session", agent, agent, event)
		cmd.Stdin = strings.NewReader(payload)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %s: %v: %s", agent, event, err, out)
		}
	}
	type board struct {
		stop    func()
		waitFor func(string)
	}
	open := func() board {
		t.Helper()
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `ulimit -n 64 && exec "$1"`, "board", atc)
		tty, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 36, Cols: 120})
		if err != nil {
			t.Fatal(err)
		}
		output := make(chan string, 16)
		stopped := make(chan struct{})
		go func() {
			defer close(output)
			buf := make([]byte, 8192)
			for {
				n, err := tty.Read(buf)
				if n > 0 {
					select {
					case output <- string(buf[:n]):
					case <-stopped:
						return
					}
				}
				if err != nil {
					return
				}
			}
		}()
		stop := sync.OnceFunc(func() {
			// No more assertions read this board. Drain the remaining frames so
			// the PTY writer can flush its final render and exit on macOS.
			go func() {
				for range output {
				}
			}()
			_, _ = tty.WriteString("q")
			if err := cmd.Wait(); err != nil && !t.Failed() {
				t.Errorf("board exit: %v", err)
			}
			close(stopped)
			_ = tty.Close()
		})
		t.Cleanup(stop)
		var history strings.Builder
		waitFor := func(pattern string) {
			t.Helper()
			re := regexp.MustCompile(pattern)
			deadline := time.After(5 * time.Second)
			for !re.MatchString(ansi.Strip(history.String())) {
				select {
				case data, ok := <-output:
					if !ok {
						t.Fatalf("board closed waiting for %q", pattern)
					}
					history.WriteString(data)
				case <-deadline:
					t.Fatalf("board did not show %q; screen output:\n%s", pattern, ansi.Strip(history.String()))
				}
			}
		}
		return board{stop, waitFor}
	}

	for _, agent := range agents {
		event := "UserPromptSubmit"
		if agent == "agy" {
			event = "PreInvocation"
		}
		hook(agent, event, "{}")
	}
	first, second := open(), open()
	for _, b := range []board{first, second} {
		for _, agent := range agents {
			b.waitFor("[⠋⠙⠸⠴⠦⠇] " + agent)
		}
	}

	// Isolate the notification directory for one commit. Both boards must
	// recover that completion without another hook or a keypress.
	live := filepath.Join(store.Dir, ".live-v1")
	if err := os.Rename(live, live+".offline"); err != nil {
		t.Fatal(err)
	}
	hook("agy", "Stop", `{"last_assistant_message":"Completed during outage","fullyIdle":true}`)
	if err := os.Rename(live+".offline", live); err != nil {
		t.Fatal(err)
	}
	for _, b := range []board{first, second} {
		b.waitFor("✓ agy · ready · Completed during outage")
	}
	hook("agy", "PreInvocation", "{}")

	// One board recreates the lost journal while the others still have its
	// predecessor mapped. All must consume subsequent completions.
	if err := os.Remove(filepath.Join(live, "events")); err != nil {
		t.Fatal(err)
	}
	replacement := open()
	replacement.waitFor("[⠋⠙⠸⠴⠦⠇] codex")
	hook("codex", "Stop", `{"last_assistant_message":"Recreated journal"}`)
	for _, b := range []board{replacement, first, second} {
		b.waitFor("✓ codex · ready · Recreated journal")
	}
	replacement.stop()

	// Delay one more board's event loop so completions must survive a backlog.
	delayed := tui.New(cfg, "", store)
	t.Cleanup(delayed.Close)
	for i := range 36 {
		hook("codex", "UserPromptSubmit", fmt.Sprintf(`{"prompt":"task %d"}`, i))
	}
	for _, agent := range agents {
		hook(agent, "Stop", `{"last_assistant_message":"finished","fullyIdle":true}`)
		second.waitFor("✓ " + agent + " · ready · finished")
	}
	for _, agent := range agents {
		first.waitFor("✓ " + agent + " · ready · finished")
	}
	caughtUp := tea.WithFilter(func(m tea.Model, msg tea.Msg) tea.Msg {
		if strings.Count(m.View(), "· ready · finished") == len(agents) {
			return tea.Quit()
		}
		return msg
	})
	wait, done := context.WithTimeout(ctx, 5*time.Second)
	defer done()
	program := tea.NewProgram(delayed, tea.WithContext(wait), tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutRenderer(), tea.WithoutSignalHandler(), caughtUp)
	if _, err := program.Run(); err != nil {
		t.Fatalf("delayed board missed completions: %v", err)
	}
	delayed.Close()
	first.stop()
	second.stop()
	for _, agent := range agents {
		hook(agent, "Stop", `{"last_assistant_message":"finished while closed","fullyIdle":true}`)
	}
	reopened := open()
	for _, agent := range agents {
		reopened.waitFor("✓ " + agent + " · ready · finished while closed")
	}
	reopened.stop()
}

func TestHookCanFinishDuringBoardSnapshot(t *testing.T) {
	t.Run("single completion", func(t *testing.T) { checkSnapshotCompletion(t, 0) })
	t.Run("completion falls out of history", func(t *testing.T) { checkSnapshotCompletion(t, 16) })
}

func checkSnapshotCompletion(t *testing.T, laterChanges int) {
	t.Helper()
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session := state.Session{ID: "agent", Agent: "codex", Sector: "active"}
	session.SetWorking()
	if err := store.Save(session); err != nil {
		t.Fatal(err)
	}
	other := state.Session{ID: "other", Agent: "claude", Sector: "archive"}
	if err := store.Save(other); err != nil {
		t.Fatal(err)
	}

	// This last directory entry lets us pause the scan after it has already
	// read the working card, exactly until the completion is committed.
	gate := store.Path("zzz-slow-record")
	if err := unix.Mkfifo(gate, 0o600); err != nil {
		t.Fatal(err)
	}
	started := make(chan tui.Model, 1)
	go func() {
		cfg := config.Config{Sectors: []config.Sector{{Name: "active"}}}
		started <- tui.New(cfg, "", store)
	}()
	var writer *os.File
	deadline := time.Now().Add(5 * time.Second)
	for {
		writer, err = os.OpenFile(gate, os.O_WRONLY|unix.O_NONBLOCK, 0)
		if err == nil {
			break
		}
		if !errors.Is(err, unix.ENXIO) || time.Now().After(deadline) {
			t.Fatalf("waiting for board snapshot: %v", err)
		}
		time.Sleep(time.Millisecond)
	}
	if err := os.Remove(gate); err != nil {
		writer.Close()
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() {
		_, err := hooks.Handle(store, "codex", "Stop", session.ID, strings.NewReader(`{"last_assistant_message":"Snapshot completion"}`))
		for i := 0; i < laterChanges && err == nil; i++ {
			_, err = hooks.Handle(store, "claude", "UserPromptSubmit", other.ID, strings.NewReader(`{}`))
		}
		finished <- err
	}()
	select {
	case err = <-finished:
	case <-time.After(2 * time.Second):
		t.Error("hook was blocked by the board's snapshot")
	}
	writer.Close()
	if err != nil {
		t.Fatal(err)
	}
	select {
	case board := <-started:
		defer board.Close()
		if !strings.Contains(board.View(), "✓ codex · ready · Snapshot completion") {
			t.Errorf("snapshot missed concurrent completion:\n%s", board.View())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("board did not finish its snapshot")
	}
}
