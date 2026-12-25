package tui

import (
	"bytes"
	"os"
	"sync/atomic"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"

	"github.com/qixuan/atc/internal/termkey"
)

// Run owns the keyboard and graphics modes only while the board has the TTY.
func (m Model) Run() error {
	opts := []tea.ProgramOption{tea.WithAltScreen()}
	if term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd()) && os.Getenv("TERM") != "dumb" {
		m.input = &boardInput{File: os.Stdin}
		opts = append(opts, tea.WithInput(m.input), tea.WithOutput(&boardOutput{File: os.Stdout}), tea.WithReportFocus())
	}
	_, err := tea.NewProgram(m, opts...).Run()
	return err
}

// The disambiguation flag makes Escape a CSI key too, so a lone ESC
// while enabled always starts a sequence, even at a read boundary.
const boardKeyFlags = ansi.KittyReportEventTypes | ansi.KittyDisambiguateEscapeCodes

// Bubble Tea v1 decodes these unbound keys by value. A raw Escape
// would combine with the next key as Alt, and unknown CSI messages
// borrow a buffer that can be overwritten by the next read.
const (
	boardEscape = "\x1b[33~" // F19
	resetFKey   = "\x1b[34~" // F20
)

type boardOutput struct {
	*os.File
	probed bool
}

// Bubble Tea enters and exits the alternate screen on every Exec handoff.
// Probe the actual event flag, restoring the original mode immediately.
func (w *boardOutput) WriteString(s string) (int, error) {
	switch s {
	case ansi.SetAltScreenSaveCursorMode:
		if !w.probed {
			w.probed = true
			s += ansi.PushKittyKeyboard(boardKeyFlags) + ansi.RequestKittyKeyboard + ansi.PopKittyKeyboard(1) +
				ansi.KittyGraphics([]byte("AAAA"), "a=q,i=71,t=d,f=24,s=1,v=1")
		}
		s += ansi.DisableKittyKeyboard
	case ansi.ResetAltScreenSaveCursorMode:
		s = ansi.PopKittyKeyboard(1) + s
	}
	return w.File.WriteString(s)
}

type boardInput struct {
	*os.File
	pending            []byte
	graphics, keyboard bool
	enabled            atomic.Bool
}

// Bubble Tea v1 treats each short read as a complete key. Frame split APC
// and CSI replies before decoding. The translations only shorten input.
func (r *boardInput) Read(p []byte) (int, error) {
	if len(p) < 128 {
		return r.File.Read(p)
	}
	n, err := r.File.Read(p[len(r.pending):])
	copy(p, r.pending)
	b := p[:len(r.pending)+n]
	r.pending = nil
	used := 0
	for len(b) > 0 {
		start := bytes.IndexByte(b, 27)
		if start == len(b)-1 && r.enabled.Load() {
			r.pending = []byte{27}
			return used + copy(p[used:], b[:start]), err
		}
		if start < 0 || start == len(b)-1 {
			return used + copy(p[used:], b), err
		}
		used += copy(p[used:], b[:start])
		b = b[start:]
		size := 1
		switch b[1] {
		case '_':
			end := bytes.Index(b[2:], []byte("\x1b\\"))
			if end < 0 {
				size = 0
			} else {
				size = end + 4
			}
		case '[':
			size = 0
			for i, c := range b[2:] {
				if c >= 0x40 && c <= 0x7e {
					size = i + 3
					break
				}
			}
		}
		if size == 0 {
			if len(b) < 128 {
				r.pending = bytes.Clone(b)
				return used, err
			}
			size = 1
		}
		used += copy(p[used:], r.translate(b[:size]))
		b = b[size:]
	}
	return used, err
}

func (r *boardInput) translate(b []byte) []byte {
	switch {
	case bytes.HasPrefix(b, []byte("\x1b_Gi=71;")):
		r.graphics = string(b) == "\x1b_Gi=71;OK\x1b\\"
	case string(b) == "\x1b[?3u":
		r.keyboard = true
	default:
		if !r.enabled.Load() || !bytes.HasPrefix(b, []byte("\x1b[")) {
			return b
		}
		seq := b[2:]
		if termkey.IsFRelease(seq) {
			return []byte(resetFKey)
		}
		// Ghostty sends explicit press, repeat, and release events for arrows.
		if len(seq) == 6 && string(seq[:4]) == "1;1:" && seq[5] >= 'A' && seq[5] <= 'D' {
			switch seq[4] {
			case '1', '2':
				return []byte{27, '[', seq[5]}
			case '3':
				return nil
			}
		}
		if termkey.IsEscapeCSI(seq) {
			return []byte(boardEscape)
		}
		if key, event := termkey.DecodeCtrlCSI(seq); event == termkey.Press {
			switch key {
			case 'c':
				return []byte{3}
			case 'u':
				return []byte{21}
			case '\\':
				return []byte{28}
			}
		}
		return b
	}
	if r.keyboard && r.graphics {
		r.enabled.Store(true)
		return []byte(resetFKey)
	}
	return nil
}
