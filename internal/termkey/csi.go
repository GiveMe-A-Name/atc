// Package termkey decodes terminal keyboard sequences used by ATC.
package termkey

import (
	"strconv"
	"strings"
)

// Event identifies the phase of a key reported by the terminal.
type Event uint8

const (
	Press Event = iota + 1
	Repeat
	Release
)

// DecodeCtrlCSI recognizes Ctrl+/ and Ctrl+T in Kitty and xterm keyboard
// sequences. seq starts after ESC [ and includes the final byte. An
// unrecognized sequence returns (0, 0).
func DecodeCtrlCSI(seq []byte) (rune, Event) {
	if len(seq) == 0 {
		return 0, 0
	}
	parts := strings.Split(string(seq[:len(seq)-1]), ";")
	var code, modifier string
	event := Press
	switch seq[len(seq)-1] {
	case 'u':
		// Kitty: key[:alternates] ; modifiers[:event] [; text] u
		if len(parts) < 2 {
			return 0, 0
		}
		code, _, _ = strings.Cut(parts[0], ":")
		var phase string
		modifier, phase, _ = strings.Cut(parts[1], ":")
		switch phase {
		case "", "1":
		case "2":
			event = Repeat
		case "3":
			event = Release
		default:
			return 0, 0
		}
	case '~':
		// xterm modifyOtherKeys: 27 ; modifiers ; key ~
		if len(parts) != 3 || parts[0] != "27" {
			return 0, 0
		}
		modifier, code = parts[1], parts[2]
	default:
		return 0, 0
	}

	// Both protocols add one to the modifier mask. Ignore CapsLock and NumLock.
	mod, err := strconv.Atoi(modifier)
	if err != nil || mod < 1 || (mod-1)&^(64|128) != 4 {
		return 0, 0
	}
	switch code {
	case "47":
		return '/', event
	case "116":
		return 't', event
	default:
		return 0, 0
	}
}
