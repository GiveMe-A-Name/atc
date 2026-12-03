package tmux_test

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/qixuan/atc/internal/tmux"
)

func TestSpawnSupportsShiftEnterAndMouseScroll(t *testing.T) {
	if err := tmux.CheckInstalled(); err != nil {
		t.Skip("tmux not installed")
	}

	sock := fmt.Sprintf("atc-test-%d", os.Getpid())
	t.Setenv("ATC_TMUX_SOCKET", sock)
	runSock := func(args ...string) (string, error) {
		full := append([]string{"-L", sock}, args...)
		out, err := exec.Command("tmux", full...).CombinedOutput()
		return string(out), err
	}
	defer func() {
		_, _ = runSock("kill-server")
	}()

	// Exercise the real exported Spawn entrypoint on an isolated tmux socket.
	target, err := tmux.Spawn("test1", "alpha", "claude", "cat -v", t.TempDir(), `C-\`, nil, nil)
	if err != nil {
		t.Fatalf("tmux.Spawn failed: %v", err)
	}
	// Re-applying ConfigureServer (as AttachCmd does) must stay idempotent.
	tmux.ConfigureServer(`C-\`)

	// User-facing behavior 1: Shift+Enter delivers CSI-u newline sequence to the agent pane.
	time.Sleep(250 * time.Millisecond)
	if out, err := runSock("send-keys", "-t", target, "S-Enter", "Enter"); err != nil {
		t.Fatalf("send-keys failed: %v (%s)", err, out)
	}
	time.Sleep(200 * time.Millisecond)

	pane, err := tmux.CaptureTail(target, 12)
	if err != nil {
		t.Fatalf("CaptureTail failed: %v", err)
	}
	if !strings.Contains(pane, "^[[13;2u") {
		t.Fatalf("expected CSI-u Shift+Enter (^[[13;2u) in pane output, got:\n%s", pane)
	}

	// User-facing behavior 2: mouse wheel scroll in copy-mode actually scrolls.
	for _, table := range []string{"copy-mode", "copy-mode-vi"} {
		keys, err := runSock("list-keys", "-T", table)
		if err != nil {
			t.Fatalf("list-keys -T %s failed: %v (%s)", table, err, keys)
		}
		if !strings.Contains(keys, "scroll-up") || !strings.Contains(keys, "scroll-down") {
			t.Fatalf("expected scroll-up/scroll-down wheel bindings in %s:\n%s", table, keys)
		}
	}

	rootKeys, err := runSock("list-keys", "-T", "root")
	if err != nil {
		t.Fatalf("list-keys -T root failed: %v (%s)", err, rootKeys)
	}
	if !strings.Contains(rootKeys, "S-Enter") {
		t.Fatalf("expected root S-Enter binding in list-keys:\n%s", rootKeys)
	}

	if err := tmux.Kill(target); err != nil {
		t.Fatalf("tmux.Kill failed: %v", err)
	}
}
