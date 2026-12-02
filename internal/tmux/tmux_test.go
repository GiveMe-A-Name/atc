package tmux

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestServerConfigEnablesShiftEnterExtendedKeys(t *testing.T) {
	if err := CheckInstalled(); err != nil {
		t.Skip("tmux not installed")
	}

	sock := fmt.Sprintf("atc-test-%d", os.Getpid())
	runSock := func(args ...string) (string, error) {
		full := append([]string{"-L", sock}, args...)
		out, err := exec.Command("tmux", full...).CombinedOutput()
		return string(out), err
	}
	defer func() {
		_, _ = runSock("kill-server")
	}()

	// Start server and configure options BEFORE new-session (matching Spawn order)
	// so even the very first pane is created with extended-keys active.
	if out, err := runSock("start-server", ";", "set-option", "-s", "exit-empty", "off"); err != nil {
		t.Fatalf("start-server failed: %v (%s)", err, out)
	}

	// Apply server config twice to verify idempotency (no duplicate array entries).
	for i := 0; i < 2; i++ {
		for _, c := range serverConfigCommands(`C-\`) {
			_, _ = runSock(c...)
		}
	}

	if out, err := runSock("new-session", "-d", "-s", "t", "cat -v"); err != nil {
		t.Fatalf("new-session failed: %v (%s)", err, out)
	}
	_, _ = runSock("set-option", "-s", "exit-empty", "on")

	opts, err := runSock("show-options", "-s")
	if err != nil {
		t.Fatalf("show-options -s failed: %v (%s)", err, opts)
	}
	for _, want := range []string{
		"extended-keys always",
		"extended-keys-format csi-u",
		"terminal-features[10] *:extkeys:RGB",
		"terminal-overrides[10] *256col*:Tc",
	} {
		if !strings.Contains(opts, want) {
			t.Fatalf("expected %q in tmux server options:\n%s", want, opts)
		}
	}

	time.Sleep(200 * time.Millisecond)
	if out, err := runSock("send-keys", "-t", "t", "S-Enter", "Enter"); err != nil {
		t.Fatalf("send-keys failed: %v (%s)", err, out)
	}
	time.Sleep(200 * time.Millisecond)

	pane, err := runSock("capture-pane", "-t", "t", "-p")
	if err != nil {
		t.Fatalf("capture-pane failed: %v (%s)", err, pane)
	}
	if !strings.Contains(pane, "^[[13;2u") {
		t.Fatalf("expected CSI-u Shift+Enter (^[[13;2u) in pane output, got:\n%s", pane)
	}

	keys, err := runSock("list-keys", "-T", "root")
	if err != nil {
		t.Fatalf("list-keys failed: %v (%s)", err, keys)
	}
	if !strings.Contains(keys, "S-Enter") {
		t.Fatalf("expected root S-Enter binding in list-keys:\n%s", keys)
	}
}
