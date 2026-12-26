package term

import (
	"bytes"
	"io"
)

type KeyKind uint8

const (
	KeyNone KeyKind = iota
	KeyRune
	KeyEnter
	KeyEsc
	KeyBackspace
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyPgUp
	KeyPgDn
	KeyCtrlC
)

type KeyEvent struct {
	Kind KeyKind
	Rune rune
}

func ReadKey(r io.Reader) (KeyEvent, error) {
	var buf [32]byte
	n, err := r.Read(buf[:])
	if err != nil {
		return KeyEvent{}, err
	}
	if n == 0 {
		return KeyEvent{}, io.EOF
	}
	return ParseKeyBytes(buf[:n]), nil
}

func ParseKeyBytes(b []byte) KeyEvent {
	if len(b) == 0 {
		return KeyEvent{}
	}
	if b[0] == 3 {
		return KeyEvent{Kind: KeyCtrlC}
	}
	if b[0] == '\r' || b[0] == '\n' {
		return KeyEvent{Kind: KeyEnter}
	}
	if b[0] == 127 || b[0] == 8 {
		return KeyEvent{Kind: KeyBackspace}
	}
	if b[0] == 0x1b {
		if len(b) == 1 {
			return KeyEvent{Kind: KeyEsc}
		}
		if len(b) >= 3 && (b[1] == '[' || b[1] == 'O') {
			switch b[2] {
			case 'A':
				return KeyEvent{Kind: KeyUp}
			case 'B':
				return KeyEvent{Kind: KeyDown}
			case 'C':
				return KeyEvent{Kind: KeyRight}
			case 'D':
				return KeyEvent{Kind: KeyLeft}
			case '5':
				if len(b) >= 4 && b[3] == '~' {
					return KeyEvent{Kind: KeyPgUp}
				}
			case '6':
				if len(b) >= 4 && b[3] == '~' {
					return KeyEvent{Kind: KeyPgDn}
				}
			}
		}
		return KeyEvent{Kind: KeyEsc}
	}
	if bytes.HasPrefix(b, []byte("\x1b")) {
		return KeyEvent{Kind: KeyEsc}
	}
	r := rune(b[0])
	if r < 128 {
		return KeyEvent{Kind: KeyRune, Rune: r}
	}
	runes := bytes.Runes(b)
	if len(runes) > 0 {
		return KeyEvent{Kind: KeyRune, Rune: runes[0]}
	}
	return KeyEvent{}
}
