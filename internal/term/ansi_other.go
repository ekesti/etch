//go:build !windows

package term

import "os"

func enableVirtualTerminal(f *os.File) bool {
	return IsTerminal(f)
}
