package zmx_test

import (
	"bytes"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qixuan/atc/internal/zmx"
)

// newRawCaptureCmd runs a tiny helper inside the PTY that disables canonical
// processing and signal generation, records every raw byte it receives into
// capturePath, and exits cleanly as soon as it receives Ctrl+\ (0x1c).
func newRawCaptureCmd(t *testing.T, capturePath string) *exec.Cmd {
	t.Helper()
	const py = `
import os, sys, termios
fd = sys.stdin.fileno()
attrs = termios.tcgetattr(fd)
attrs[0] = 0
attrs[3] = 0
attrs[6][termios.VMIN] = 1
attrs[6][termios.VTIME] = 0
termios.tcsetattr(fd, termios.TCSANOW, attrs)
sys.stdout.write("CAPTURE-READY\n")
sys.stdout.flush()
data = bytearray()
while True:
    b = os.read(fd, 1)
    if not b:
        break
    data.extend(b)
    if b == b"\x1c":
        break
with open(sys.argv[1], "wb") as f:
    f.write(data)
`
	return exec.Command("python3", "-c", py, capturePath)
}

func runCaptureWithInput(t *testing.T, writeFn func(w io.Writer)) (zmx.AttachOutcome, []byte) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("requires python3")
	}

	capturePath := filepath.Join(t.TempDir(), "captured.bin")
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	ready := make(chan struct{})
	var outMu sync.Mutex
	var outBuf bytes.Buffer
	outStr := func() string {
		outMu.Lock()
		defer outMu.Unlock()
		return outBuf.String()
	}
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		var buf [1024]byte
		signaled := false
		for {
			n, err := outR.Read(buf[:])
			if n > 0 {
				outMu.Lock()
				outBuf.Write(buf[:n])
				hasReady := !signaled && strings.Contains(outBuf.String(), "CAPTURE-READY")
				outMu.Unlock()
				if hasReady {
					signaled = true
					close(ready)
				}
			}
			if err != nil {
				return
			}
		}
	}()

	type result struct {
		outcome zmx.AttachOutcome
		err     error
	}
	resCh := make(chan result, 1)
	go func() {
		outcome, err := zmx.RunAttached(newRawCaptureCmd(t, capturePath), inR, outW, func() error { return nil })
		_ = outW.Close()
		resCh <- result{outcome: outcome, err: err}
	}()

	select {
	case <-ready:
	case res := <-resCh:
		t.Fatalf("RunAttached exited before ready: outcome=%v err=%v out=%q", res.outcome, res.err, outStr())
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for capture helper ready; out=%q", outStr())
	}

	writeFn(inW)

	// Intentionally do NOT close inW before RunAttached returns: this verifies
	// that a non-cancelable blocking io.PipeReader cannot deadlock teardown.
	var res result
	select {
	case res = <-resCh:
	case <-time.After(5 * time.Second):
		_ = inW.Close()
		t.Fatal("RunAttached deadlocked on teardown with non-cancelable stdin")
	}
	_ = inW.Close()
	<-outDone

	if res.err != nil {
		t.Fatalf("RunAttached returned error: %v", res.err)
	}
	captured, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatalf("read capture file: %v", err)
	}
	return res.outcome, captured
}

func TestRunAttachedCtrlSlashTriggers(t *testing.T) {
	cases := []struct {
		name     string
		prefix   string
		trigger  string
		wantRecv string
	}{
		{
			name:     "legacy 0x1f",
			prefix:   "abc",
			trigger:  "\x1f",
			wantRecv: "abc\x1c",
		},
		{
			name:     "kitty CSI u",
			prefix:   "hi",
			trigger:  "\x1b[47;5u",
			wantRecv: "hi\x1c",
		},
		{
			name:     "kitty CSI u explicit press event",
			trigger:  "\x1b[47;5:1u",
			wantRecv: "\x1c",
		},
		{
			name:     "kitty CSI u with CapsLock bit",
			trigger:  "\x1b[47;69u",
			wantRecv: "\x1c",
		},
		{
			name:     "kitty CSI u with NumLock bit",
			trigger:  "\x1b[47;133u",
			wantRecv: "\x1c",
		},
		{
			name:     "kitty CSI u with CapsLock and NumLock bits",
			trigger:  "\x1b[47;197u",
			wantRecv: "\x1c",
		},
		{
			name:     "xterm modifyOtherKeys",
			trigger:  "\x1b[27;5;47~",
			wantRecv: "\x1c",
		},
		{
			name:     "xterm modifyOtherKeys with CapsLock bit",
			trigger:  "\x1b[27;69;47~",
			wantRecv: "\x1c",
		},
		{
			name:     "kitty CSI u fullwidth slash",
			prefix:   "zh",
			trigger:  "\x1b[65295;5u",
			wantRecv: "zh\x1c",
		},
		{
			name:     "kitty CSI u base layout key overrides CJK fallback",
			trigger:  "\x1b[12289::47;5u",
			wantRecv: "\x1c",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outcome, got := runCaptureWithInput(t, func(w io.Writer) {
				_, _ = io.WriteString(w, tc.prefix+tc.trigger)
			})
			if outcome != zmx.AttachToggleShell {
				t.Fatalf("expected AttachToggleShell, got %v", outcome)
			}
			if string(got) != tc.wantRecv {
				t.Fatalf("forwarded bytes = %s, want %s", hex.EncodeToString(got), hex.EncodeToString([]byte(tc.wantRecv)))
			}
		})
	}
}

func TestRunAttachedCtrlBackslashTriggers(t *testing.T) {
	cases := []struct {
		name     string
		prefix   string
		trigger  string
		wantRecv string
	}{
		{
			name:     "kitty CSI u backslash",
			prefix:   "draft",
			trigger:  "\x1b[92;5u",
			wantRecv: "draft\x1c",
		},
		{
			name:     "kitty CSI u explicit press",
			trigger:  "\x1b[92;5:1u",
			wantRecv: "\x1c",
		},
		{
			name:     "kitty-1 Chinese IME ideographic comma",
			prefix:   "你好、",
			trigger:  "\x1b[12289;5u",
			wantRecv: "你好、\x1c",
		},
		{
			name:     "kitty-5 Chinese IME with base layout key",
			prefix:   "中文",
			trigger:  "\x1b[12289::92;5u",
			wantRecv: "中文\x1c",
		},
		{
			name:     "kitty CSI u fullwidth backslash",
			trigger:  "\x1b[65340;5u",
			wantRecv: "\x1c",
		},
		{
			name:     "xterm modifyOtherKeys backslash",
			trigger:  "\x1b[27;5;92~",
			wantRecv: "\x1c",
		},
		{
			name:     "xterm modifyOtherKeys ideographic comma",
			trigger:  "\x1b[27;5;12289~",
			wantRecv: "\x1c",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outcome, got := runCaptureWithInput(t, func(w io.Writer) {
				split := len(tc.trigger) / 2
				_, _ = io.WriteString(w, tc.prefix+tc.trigger[:split])
				time.Sleep(2 * time.Millisecond)
				_, _ = io.WriteString(w, tc.trigger[split:])
			})
			if outcome != zmx.AttachDetached {
				t.Fatalf("expected AttachDetached, got %v", outcome)
			}
			if string(got) != tc.wantRecv {
				t.Fatalf("forwarded bytes = %s, want %s", hex.EncodeToString(got), hex.EncodeToString([]byte(tc.wantRecv)))
			}
		})
	}
}

func TestRunAttachedMinimapShortcut(t *testing.T) {
	for _, key := range []string{
		"\x1b[59;5u",
		"\x1b[59;5:1u",
		"\x1b[27;5;59~",
		"\x1b[65307;5u",
		"\x1b[65307::59;5u",
		"\x1b[27;5;65307~",
	} {
		outcome, got := runCaptureWithInput(t, func(w io.Writer) {
			split := len(key) / 2
			_, _ = io.WriteString(w, "draft;"+key[:split])
			time.Sleep(2 * time.Millisecond)
			_, _ = io.WriteString(w, key[split:])
		})
		if outcome != zmx.AttachResume || string(got) != "draft;\x1c" {
			t.Fatalf("Ctrl+; %q: outcome %v, agent received %q", key, outcome, got)
		}
	}
}

func TestRunAttachedPassthroughSuppressAndNonCancelableExit(t *testing.T) {
	outcome, got := runCaptureWithInput(t, func(w io.Writer) {
		// Bare ESC must flush after escFlushTimeout without stalling.
		_, _ = io.WriteString(w, "\x1b")
		time.Sleep(40 * time.Millisecond)

		// Legacy Alt+Ctrl+/ must forward intact without triggering.
		_, _ = io.WriteString(w, "\x1b\x1f")

		// Non-matching CSI sequences and non-Ctrl-only modifiers must pass through.
		_, _ = io.WriteString(w, "\x1b[A")               // arrow up
		_, _ = io.WriteString(w, "\x1b[?0u")             // Kitty query
		_, _ = io.WriteString(w, "\x1b[200~ok\x1b[201~") // bracketed paste
		_, _ = io.WriteString(w, "\x1b[47;6u")           // Ctrl+Shift+/
		_, _ = io.WriteString(w, "\x1b[47;7u")           // Ctrl+Alt+/
		_, _ = io.WriteString(w, "\x1b[27;6;47~")        // modifyOtherKeys Ctrl+Shift+/

		// Kitty Ctrl+/ repeat and release events must be suppressed (neither trigger nor forward).
		_, _ = io.WriteString(w, "\x1b[47;5:2u")
		_, _ = io.WriteString(w, "\x1b[47;5:3u")

		// F2, Ctrl+T and ordinary semicolons/CJK punctuation pass through.
		_, _ = io.WriteString(w, "\x1bOQ\x1b[1;1:3Q\x14\x1b[116;5u;\x1b[59;1u\x1b[59;6u")
		_, _ = io.WriteString(w, "、；\x1b[12289;1u\x1b[12289;6u\x1b[65307;1u\x1b[65307;6u")
		// Holding or releasing Ctrl+; or Ctrl+\ (including IME codes) must not trigger or forward.
		_, _ = io.WriteString(w, "\x1b[59;5:2u\x1b[59;5:3u\x1b[65307;5:2u\x1b[65307;5:3u")
		_, _ = io.WriteString(w, "\x1b[92;5:2u\x1b[92;5:3u\x1b[12289;5:2u\x1b[12289;5:3u\x1b[12289::92;5:3u")

		// Normal Ctrl+\ detach must exit RunAttached with AttachDetached.
		_, _ = io.WriteString(w, "\x1c")
	})

	if outcome != zmx.AttachDetached {
		t.Fatalf("expected AttachDetached, got %v", outcome)
	}
	want := "\x1b" +
		"\x1b\x1f" +
		"\x1b[A" +
		"\x1b[?0u" +
		"\x1b[200~ok\x1b[201~" +
		"\x1b[47;6u" +
		"\x1b[47;7u" +
		"\x1b[27;6;47~" +
		"\x1bOQ\x1b[1;1:3Q\x14\x1b[116;5u;\x1b[59;1u\x1b[59;6u" +
		"、；\x1b[12289;1u\x1b[12289;6u\x1b[65307;1u\x1b[65307;6u" +
		"\x1c"
	if string(got) != want {
		t.Fatalf("forwarded bytes mismatch:\n got: %q (%s)\nwant: %q (%s)",
			string(got), hex.EncodeToString(got), want, hex.EncodeToString([]byte(want)))
	}
}
