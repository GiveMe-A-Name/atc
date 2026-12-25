// Package termkey decodes terminal keyboard sequences used by ATC.
package termkey

import (
	"strconv"
	"strings"
	"unicode"
)

// Event identifies the phase of a key reported by the terminal.
type Event uint8

const (
	Press Event = iota + 1
	Repeat
	Release
)

// DecodeCtrlCSI recognizes Ctrl-only ASCII keys (including non-ASCII layout
// keys that carry an ASCII base layout key or CJK punctuation equivalents) in
// Kitty and xterm keyboard sequences. seq starts after ESC [ and includes the
// final byte.
func DecodeCtrlCSI(seq []byte) (rune, Event) {
	key, modifiers, event := decodeCSI(seq)
	if modifiers != 4 {
		return 0, 0
	}
	return key, event
}

// IsEscapeCSI reports an unmodified Escape press in an extended key sequence.
func IsEscapeCSI(seq []byte) bool {
	key, modifiers, event := decodeCSI(seq)
	return key == '\x1b' && modifiers == 0 && event == Press
}

func decodeCSI(seq []byte) (rune, int, Event) {
	if len(seq) == 0 {
		return 0, 0, 0
	}
	parts := strings.Split(string(seq[:len(seq)-1]), ";")
	var code, base string
	modifier := "1"
	event := Press
	switch seq[len(seq)-1] {
	case 'u':
		// Kitty: key[:shifted[:base]] ; modifiers[:event] [; text] u
		keyParts := strings.Split(parts[0], ":")
		if len(keyParts) > 3 {
			return 0, 0, 0
		}
		code = keyParts[0]
		if len(keyParts) == 3 {
			base = keyParts[2]
		}
		if len(parts) >= 2 {
			var phase string
			modifier, phase, _ = strings.Cut(parts[1], ":")
			switch phase {
			case "", "1":
			case "2":
				event = Repeat
			case "3":
				event = Release
			default:
				return 0, 0, 0
			}
		}
	case '~':
		// xterm modifyOtherKeys: 27 ; modifiers ; key ~
		if len(parts) != 3 || parts[0] != "27" {
			return 0, 0, 0
		}
		modifier, code = parts[1], parts[2]
	default:
		return 0, 0, 0
	}

	// Both protocols add one to the modifier mask. Ignore CapsLock and NumLock.
	mod, err := strconv.Atoi(modifier)
	if err != nil || mod < 1 {
		return 0, 0, 0
	}
	key, err := strconv.Atoi(code)
	if err != nil || key <= 0 || key > unicode.MaxRune {
		return 0, 0, 0
	}
	r, ok := normalizeASCIIKey(rune(key), base)
	if !ok {
		return 0, 0, 0
	}
	return r, (mod - 1) &^ (64 | 128), event
}

func normalizeASCIIKey(key rune, base string) (rune, bool) {
	if key > 0 && key <= 127 {
		return key, true
	}
	if base != "" {
		b, err := strconv.Atoi(base)
		if err != nil {
			return 0, false
		}
		if b > 0 && b <= 127 {
			return rune(b), true
		}
	}
	switch key {
	case '、', '＼':
		return '\\', true
	case '；':
		return ';', true
	case '／':
		return '/', true
	default:
		return 0, false
	}
}

// IsFRelease also recognizes a release with a changed modifier state.
func IsFRelease(seq []byte) bool {
	key, _, event := decodeCSI(seq)
	return key == 'f' && event == Release
}
