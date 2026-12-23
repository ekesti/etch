//go:build linux

package term

import (
	"sync"

	"golang.org/x/sys/unix"
)

func EnterRawMode(fd int) (func(), bool) {
	return enterRawMode(fd, false)
}

// EnterRawModeNoISIG enters raw mode with ISIG cleared so Ctrl+C arrives as
// byte 0x03 (KeyCtrlC) on the reader goroutine instead of delivering SIGINT.
func EnterRawModeNoISIG(fd int) (func(), bool) {
	return enterRawMode(fd, true)
}

func enterRawMode(fd int, disableISIG bool) (func(), bool) {
	orig, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return func() {}, false
	}
	raw := *orig
	raw.Lflag &^= unix.ECHO | unix.ICANON
	if disableISIG {
		raw.Lflag &^= unix.ISIG
	}
	raw.Iflag &^= unix.IXON | unix.ICRNL
	raw.Cc[unix.VMIN] = 1
	raw.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &raw); err != nil {
		return func() {}, false
	}
	var once sync.Once
	restoreCopy := *orig
	return func() {
		once.Do(func() {
			_ = unix.IoctlSetTermios(fd, unix.TCSETS, &restoreCopy)
		})
	}, true
}

func Size(fd int) (width, height int) {
	ws, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ)
	if err != nil || ws == nil || ws.Col == 0 || ws.Row == 0 {
		return 100, 30
	}
	return int(ws.Col), int(ws.Row)
}
