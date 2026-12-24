//go:build windows

package term

import (
	"os"
	"sync"

	"golang.org/x/sys/windows"
)

func EnterRawMode(fd int) (func(), bool) {
	return enterRawMode(fd, false)
}

// EnterRawModeNoISIG enters raw mode with ENABLE_PROCESSED_INPUT cleared so
// Ctrl+C arrives as byte 0x03 (KeyCtrlC) instead of terminating via CTRL_C_EVENT.
func EnterRawModeNoISIG(fd int) (func(), bool) {
	return enterRawMode(fd, true)
}

func enterRawMode(fd int, disableISIG bool) (func(), bool) {
	inHandle := windows.Handle(fd)
	var origIn uint32
	if err := windows.GetConsoleMode(inHandle, &origIn); err != nil {
		return func() {}, false
	}

	rawIn := origIn
	rawIn &^= windows.ENABLE_ECHO_INPUT | windows.ENABLE_LINE_INPUT
	if disableISIG {
		rawIn &^= windows.ENABLE_PROCESSED_INPUT
	} else {
		rawIn |= windows.ENABLE_PROCESSED_INPUT
	}
	if err := windows.SetConsoleMode(inHandle, rawIn|windows.ENABLE_VIRTUAL_TERMINAL_INPUT); err != nil {
		// Older conhost builds without VT input: fall back without ENABLE_VIRTUAL_TERMINAL_INPUT.
		if err := windows.SetConsoleMode(inHandle, rawIn); err != nil {
			return func() {}, false
		}
	}

	// Best-effort enable VT100 escape processing on stdout and restore on exit.
	var (
		outHandle    windows.Handle
		origOut      uint32
		restoredOut  bool
	)
	if os.Stdout != nil {
		oh := windows.Handle(os.Stdout.Fd())
		if err := windows.GetConsoleMode(oh, &origOut); err == nil {
			if origOut&windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING == 0 {
				if windows.SetConsoleMode(oh, origOut|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING) == nil {
					outHandle = oh
					restoredOut = true
				}
			}
		}
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			_ = windows.SetConsoleMode(inHandle, origIn)
			if restoredOut {
				_ = windows.SetConsoleMode(outHandle, origOut)
			}
		})
	}, true
}

func Size(fd int) (width, height int) {
	var info windows.ConsoleScreenBufferInfo
	err := windows.GetConsoleScreenBufferInfo(windows.Handle(fd), &info)
	if err != nil && os.Stdout != nil {
		err = windows.GetConsoleScreenBufferInfo(windows.Handle(os.Stdout.Fd()), &info)
	}
	if err != nil {
		return 100, 30
	}
	w := int(info.Window.Right - info.Window.Left + 1)
	h := int(info.Window.Bottom - info.Window.Top + 1)
	if w <= 0 || h <= 0 {
		return 100, 30
	}
	return w, h
}
