package zmx

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/creack/pty"
	"github.com/muesli/cancelreader"
)

// AttachOutcome describes why a proxied zmx attach session returned.
type AttachOutcome int

const (
	// AttachDetached indicates normal session exit or Ctrl+\ detach to the board.
	AttachDetached AttachOutcome = iota
	// AttachOpenShell indicates the user pressed Ctrl+/ to open a temporary shell.
	AttachOpenShell
)

const (
	ctrlSlashByte  = 0x1f
	ctrlDetachByte = 0x1c
	escByte        = 0x1b

	escFlushTimeout = 15 * time.Millisecond
	detachTimeout   = 1 * time.Second
	drainTimeout    = 200 * time.Millisecond
	maxCSILen       = 32
)

// RunAttached runs a zmx attach command inside a local PTY so ATC can intercept
// Ctrl+/ (legacy 0x1f, Kitty CSI u, or xterm modifyOtherKeys) while forwarding
// all other terminal I/O and window resizes transparently. When Ctrl+/ is
// pressed, RunAttached sends Ctrl+\ to detach zmx cleanly and returns
// AttachOpenShell.
func RunAttached(cmd *exec.Cmd, stdin io.Reader, stdout io.Writer) (AttachOutcome, error) {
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

	// Pump output from the child PTY to stdout.
	outDone := make(chan struct{})
	go func() {
		defer close(outDone)
		_, _ = io.Copy(stdout, ptmx)
	}()

	// Pump input from stdin through the Ctrl+/ scanner to the child PTY.
	cr, crErr := cancelreader.NewReader(stdin)
	var openShell atomic.Bool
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
		var scanner ctrlSlashScanner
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
				forward, triggered := scanner.feed(chunk)
				if len(forward) > 0 {
					_, _ = ptmx.Write(forward)
				}
				if triggered {
					openShell.Store(true)
					_, _ = ptmx.Write([]byte{ctrlDetachByte})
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

	if waitErr != nil {
		return AttachDetached, waitErr
	}
	if openShell.Load() {
		return AttachOpenShell, nil
	}
	return AttachDetached, nil
}

type csiAction int

const (
	csiForward csiAction = iota
	csiTrigger
	csiSuppress
)

type ctrlSlashScanner struct {
	pending []byte
}

func (s *ctrlSlashScanner) hasPending() bool {
	return len(s.pending) > 0
}

func (s *ctrlSlashScanner) flush() []byte {
	if len(s.pending) == 0 {
		return nil
	}
	out := s.pending
	s.pending = nil
	return out
}

func (s *ctrlSlashScanner) feed(data []byte) (forward []byte, triggered bool) {
	var buf []byte
	if len(s.pending) > 0 {
		buf = append(s.pending, data...)
		s.pending = nil
	} else {
		buf = data
	}

	i := 0
	for i < len(buf) {
		idx := bytes.IndexAny(buf[i:], "\x1f\x1b")
		if idx < 0 {
			forward = append(forward, buf[i:]...)
			return forward, false
		}
		j := i + idx
		if j > i {
			forward = append(forward, buf[i:j]...)
		}

		if buf[j] == ctrlSlashByte {
			return forward, true
		}

		// buf[j] == escByte
		rem := buf[j:]
		if len(rem) == 1 {
			s.pending = append([]byte(nil), rem...)
			return forward, false
		}
		if rem[1] != '[' {
			if rem[1] == ctrlSlashByte {
				forward = append(forward, escByte, ctrlSlashByte)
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
				return forward, false
			}
			forward = append(forward, escByte, '[')
			i = j + 2
			continue
		}

		if rem[k] == 'u' || rem[k] == '~' {
			seq := rem[:k+1]
			switch classifyCtrlSlashCSI(seq) {
			case csiTrigger:
				return forward, true
			case csiSuppress:
				i = j + k + 1
				continue
			default:
				forward = append(forward, seq...)
				i = j + k + 1
				continue
			}
		}

		// Not a CSI u/~ sequence; forward ESC [ and keep scanning the rest so
		// any subsequent Ctrl+/ in the same chunk is still detected.
		forward = append(forward, escByte, '[')
		i = j + 2
	}

	return forward, false
}

func isCSIParamByte(b byte) bool {
	return (b >= '0' && b <= '9') || b == ';' || b == ':'
}

func classifyCtrlSlashCSI(seq []byte) csiAction {
	if len(seq) < 4 || seq[0] != escByte || seq[1] != '[' {
		return csiForward
	}
	final := seq[len(seq)-1]
	body := string(seq[2 : len(seq)-1])

	switch final {
	case 'u':
		// Kitty keyboard protocol: CSI <key>[:...] ; <mods>[:<event>] [; <text>] u
		parts := strings.Split(body, ";")
		if len(parts) < 2 {
			return csiForward
		}
		keyCode, _, _ := strings.Cut(parts[0], ":")
		if keyCode != "47" {
			return csiForward
		}
		modStr, eventStr, _ := strings.Cut(parts[1], ":")
		if !isCtrlOnlyModifier(modStr) {
			return csiForward
		}
		switch eventStr {
		case "", "1":
			return csiTrigger
		case "2", "3":
			return csiSuppress
		default:
			return csiForward
		}

	case '~':
		// xterm modifyOtherKeys mode 2: CSI 27 ; <mods> ; 47 ~
		parts := strings.Split(body, ";")
		if len(parts) != 3 || parts[0] != "27" || parts[2] != "47" {
			return csiForward
		}
		if !isCtrlOnlyModifier(parts[1]) {
			return csiForward
		}
		return csiTrigger
	}
	return csiForward
}

func isCtrlOnlyModifier(modStr string) bool {
	modNum, err := strconv.Atoi(modStr)
	if err != nil || modNum < 1 {
		return false
	}
	// Strip CapsLock (64) and NumLock (128) lock bits; Ctrl alone is bit 4.
	mods := (modNum - 1) &^ (64 | 128)
	return mods == 4
}
