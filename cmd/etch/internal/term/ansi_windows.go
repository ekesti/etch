//go:build windows

package term

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

func enableVirtualTerminal(f *os.File) bool {
	if !IsTerminal(f) {
		return false
	}
	h := windows.Handle(f.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		// Non-conhost PTY (e.g. MSYS2/Git Bash/mintty) reports ModeCharDevice
		// but rejects GetConsoleMode; honor TERM when present and non-dumb.
		t := strings.TrimSpace(os.Getenv("TERM"))
		return t != "" && !strings.EqualFold(t, "dumb")
	}
	if mode&windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING != 0 {
		return true
	}
	return windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING) == nil
}
