package zmx

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/creack/pty"
	"github.com/muesli/cancelreader"

	"github.com/qixuan/atc/internal/termkey"
)

// AttachOutcome describes why a proxied zmx attach session returned.
type AttachOutcome int

const (
	// AttachDetached indicates normal session exit or Ctrl+/ detach to the board.
	AttachDetached AttachOutcome = iota
	// AttachToggleShell indicates the user pressed Ctrl+\ to enter or leave a workspace shell.
	AttachToggleShell
	// AttachResume requests a repaint of the same persistent session after a minimap visit.
	AttachResume
)

const (
	ctrlSlashByte     = 0x1f
	ctrlBackslashByte = 0x1c
	escByte           = 0x1b

	escFlushTimeout = 15 * time.Millisecond
	detachTimeout   = 1 * time.Second
	drainTimeout    = 200 * time.Millisecond
	maxCSILen       = 32
)

// RunAttached runs a zmx attach command inside a local PTY so ATC can intercept
// Ctrl+/ and Ctrl+\ (legacy bytes, Kitty CSI u, or xterm modifyOtherKeys)
// including IME-mapped sequences, and, when showMap is supplied,
// extended Ctrl+; while forwarding all other terminal I/O and window resizes
// transparently. When an intercepted shortcut is pressed, RunAttached sends
// Ctrl+\ (0x1c) to detach zmx cleanly and returns the matching AttachOutcome.
// AttachResume tells the caller to reattach by ID.
func RunAttached(cmd *exec.Cmd, stdin io.Reader, stdout io.Writer, showMap func() error) (AttachOutcome, error) {
	return runAttached(cmd, stdin, stdout, showMap, false)
}

// RunWorkspaceShell leaves Ctrl+/ to the terminal driver or foreground app.
// Ctrl+\ ends only this attach client, never the shell or another viewer.
func RunWorkspaceShell(cmd *exec.Cmd, stdin io.Reader, stdout io.Writer) (AttachOutcome, error) {
	cmd.Env = append(cmd.Environ(), "ZMX_NO_DETACH_KEY=1")
	return runAttached(cmd, stdin, stdout, nil, true)
}

func runAttached(cmd *exec.Cmd, stdin io.Reader, stdout io.Writer, showMap func() error, workspaceShell bool) (AttachOutcome, error) {
	if stdin == nil {
		stdin = os.Stdin
	}
	if stdout == nil {
		stdout = os.Stdout
	}

	var inFile, sizeFile *os.File
	if f, ok := stdin.(*os.File); ok && term.IsTerminal(f.Fd()) {
		inFile = f
		sizeFile = f
	}
	if sizeFile == nil {
		if f, ok := stdout.(*os.File); ok && term.IsTerminal(f.Fd()) {
			sizeFile = f
		}
	}

	if inFile != nil {
		oldState, err := term.MakeRaw(inFile.Fd())
		if err == nil {
			defer func() { _ = term.Restore(inFile.Fd(), oldState) }()
		}
	}

	var (
		ptmx *os.File
		err  error
	)
	if sizeFile != nil {
		if ws, wsErr := pty.GetsizeFull(sizeFile); wsErr == nil {
			ptmx, err = pty.StartWithSize(cmd, ws)
		} else {
			ptmx, err = pty.Start(cmd)
		}
	} else {
		ptmx, err = pty.Start(cmd)
	}
	if err != nil {
		return AttachDetached, err
	}

	var closePTMXOnce sync.Once
	closePTMX := func() {
		closePTMXOnce.Do(func() {
			_ = ptmx.Close()
		})
	}
	defer closePTMX()

	// Forward terminal resize events to the child PTY.
	stopWinch := make(chan struct{})
	winchDone := make(chan struct{})
	if sizeFile != nil {
		winchCh := make(chan os.Signal, 1)
		signal.Notify(winchCh, syscall.SIGWINCH)
		go func() {
			defer close(winchDone)
			defer signal.Stop(winchCh)
			for {
				select {
				case <-stopWinch:
					return
				case <-winchCh:
					if ws, wsErr := pty.GetsizeFull(sizeFile); wsErr == nil {
						_ = pty.Setsize(ptmx, ws)
					}
				}
			}
		}()
	} else {
		close(winchDone)
	}

	// Hold only the final detach bytes for a map visit. zmx normally resets the
	// terminal on detach; replay those bytes after the user closes the map.
	output := &attachOutput{dst: stdout}
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		_, _ = io.Copy(output, ptmx)
	}()

	// Pump input from stdin through the shortcut scanner to the child PTY.
	cr, crErr := cancelreader.NewReader(stdin)
	var outcome AttachOutcome
	var signaledClient bool
	detachTriggered := make(chan struct{})
	var detachOnce sync.Once
	signalDetach := func() {
		detachOnce.Do(func() { close(detachTriggered) })
	}

	stopInput := make(chan struct{})
	var stopInputOnce sync.Once
	var readerCanceled atomic.Bool
	cancelInput := func() {
		stopInputOnce.Do(func() {
			close(stopInput)
			if cr != nil && cr.Cancel() {
				readerCanceled.Store(true)
			}
		})
	}

	readerDone := make(chan struct{})
	scannerDone := make(chan struct{})
	chunks := make(chan []byte, 4)

	var inputSrc io.Reader = stdin
	if crErr == nil {
		inputSrc = cr
	}

	go func() {
		defer close(readerDone)
		defer close(chunks)
		var buf [4096]byte
		for {
			n, rerr := inputSrc.Read(buf[:])
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				select {
				case chunks <- cp:
				case <-stopInput:
					return
				}
			}
			if rerr != nil {
				return
			}
		}
	}()

	go func() {
		defer close(scannerDone)
		scanner := shortcutScanner{mapEnabled: showMap != nil, workspaceShell: workspaceShell}
		var flushTimer *time.Timer
		var flushCh <-chan time.Time
		stopTimer := func() {
			if flushTimer != nil {
				if !flushTimer.Stop() {
					select {
					case <-flushTimer.C:
					default:
					}
				}
				flushCh = nil
			}
		}
		defer stopTimer()

		armTimer := func() {
			if flushTimer == nil {
				flushTimer = time.NewTimer(escFlushTimeout)
			} else {
				stopTimer()
				flushTimer.Reset(escFlushTimeout)
			}
			flushCh = flushTimer.C
		}

		for {
			select {
			case <-stopInput:
				return
			case chunk, ok := <-chunks:
				if !ok {
					return
				}
				forward, nextOutcome, triggered := scanner.feed(chunk)
				if len(forward) > 0 {
					_, _ = ptmx.Write(forward)
				}
				if triggered {
					outcome = nextOutcome
					if outcome == AttachResume {
						output.hold()
					}
					if workspaceShell {
						// Signal only this client so zmx restores the terminal and the job keeps running.
						// zmx 1.0.2 has no ordered detach with its detach key disabled:
						// input just before Ctrl+\ can still be queued
						// in the PTY and lost if SIGTERM arrives before zmx reads it.
						signaledClient = cmd.Process.Signal(syscall.SIGTERM) == nil
					} else {
						_, _ = ptmx.Write([]byte{ctrlBackslashByte})
					}
					signalDetach()
					cancelInput()
					return
				}
				if scanner.hasPending() {
					armTimer()
				} else {
					stopTimer()
				}
			case <-flushCh:
				flushCh = nil
				if flushed := scanner.flush(); len(flushed) > 0 {
					_, _ = ptmx.Write(flushed)
				}
			}
		}
	}()

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	var waitErr error
	select {
	case waitErr = <-waitDone:
	case <-detachTriggered:
		select {
		case waitErr = <-waitDone:
		case <-time.After(detachTimeout):
			if cmd.Process != nil {
				_ = cmd.Process.Signal(syscall.SIGTERM)
			}
			waitErr = <-waitDone
		}
	}

	cancelInput()
	<-scannerDone
	if cr != nil {
		if readerCanceled.Load() {
			// Wait for the cancelreader goroutine to finish before closing its kqueue/pipe.
			<-readerDone
		}
		_ = cr.Close()
	}

	// Stop resize forwarding before closing ptmx to avoid TIOCSWINSZ on a closed/reused fd.
	close(stopWinch)
	<-winchDone

	// Drain any final terminal reset bytes written by zmx on detach.
	select {
	case <-outDone:
	case <-time.After(drainTimeout):
		closePTMX()
		select {
		case <-outDone:
		case <-time.After(50 * time.Millisecond):
		}
	}
	closePTMX()

	if signaledClient && cmd.ProcessState != nil && cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() == syscall.SIGTERM {
		waitErr = nil // expected termination of just our workspace attach client
	}
	if outcome == AttachResume {
		defer output.release()
		if waitErr == nil {
			waitErr = showMap()
		}
	}
	return outcome, waitErr
}

// Only the detach handshake produces buffered data. The zmx client has
// already exited by the time the user begins browsing.
type attachOutput struct {
	mu   sync.Mutex
	dst  io.Writer
	tail *bytes.Buffer
}

func (o *attachOutput) Write(b []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.tail != nil {
		return o.tail.Write(b)
	}
	return o.dst.Write(b)
}

func (o *attachOutput) hold() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.tail = new(bytes.Buffer)
}

func (o *attachOutput) release() {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, _ = o.tail.WriteTo(o.dst)
	o.tail = nil
}

type shortcutScanner struct {
	mapEnabled     bool
	workspaceShell bool
	pending        []byte
}

func (s *shortcutScanner) hasPending() bool {
	return len(s.pending) > 0
}

func (s *shortcutScanner) flush() []byte {
	if len(s.pending) == 0 {
		return nil
	}
	out := s.pending
	s.pending = nil
	return out
}

func (s *shortcutScanner) feed(data []byte) (forward []byte, outcome AttachOutcome, triggered bool) {
	var buf []byte
	if len(s.pending) > 0 {
		buf = append(s.pending, data...)
		s.pending = nil
	} else {
		buf = data
	}

	i := 0
	for i < len(buf) {
		idx := bytes.IndexAny(buf[i:], "\x1c\x1f\x1b")
		if idx < 0 {
			forward = append(forward, buf[i:]...)
			return forward, AttachDetached, false
		}
		j := i + idx
		if j > i {
			forward = append(forward, buf[i:j]...)
		}

		switch buf[j] {
		case ctrlSlashByte:
			if !s.workspaceShell {
				return forward, AttachDetached, true
			}
			forward = append(forward, buf[j])
			i = j + 1
			continue
		case ctrlBackslashByte:
			return forward, AttachToggleShell, true
		}

		// buf[j] == escByte
		rem := buf[j:]
		if len(rem) == 1 {
			s.pending = append([]byte(nil), rem...)
			return forward, AttachDetached, false
		}
		if rem[1] != '[' {
			if rem[1] == ctrlSlashByte {
				forward = append(forward, escByte, rem[1])
				i = j + 2
				continue
			}
			forward = append(forward, escByte)
			i = j + 1
			continue
		}

		// Scan potential CSI u / modifyOtherKeys parameters (digits, ';', ':').
		k := 2
		for k < len(rem) && k < maxCSILen && isCSIParamByte(rem[k]) {
			k++
		}
		if k == len(rem) {
			if len(rem) < maxCSILen {
				s.pending = append([]byte(nil), rem...)
				return forward, AttachDetached, false
			}
			forward = append(forward, escByte, '[')
			i = j + 2
			continue
		}

		if rem[k] == 'u' || rem[k] == '~' {
			key, event := termkey.DecodeCtrlCSI(rem[2 : k+1])
			switch {
			case key == '/' && !s.workspaceShell:
				if event == termkey.Press {
					return forward, AttachDetached, true
				}
			case key == '\\':
				if event == termkey.Press {
					return forward, AttachToggleShell, true
				}
			case key == ';' && s.mapEnabled:
				if event == termkey.Press {
					return forward, AttachResume, true
				}
			default:
				forward = append(forward, rem[:k+1]...)
			}
			// Consume repeat and release events for enabled shortcuts.
			i = j + k + 1
			continue
		}

		// Not a CSI u/~ sequence; forward ESC [ and keep scanning the rest so
		// any subsequent shortcut in the same chunk is still detected.
		forward = append(forward, escByte, '[')
		i = j + 2
	}

	return forward, AttachDetached, false
}

func isCSIParamByte(b byte) bool {
	return (b >= '0' && b <= '9') || b == ';' || b == ':'
}
