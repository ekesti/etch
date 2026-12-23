//go:build !windows

package ctlcmd

import (
	"os"
	"syscall"
)

func interactiveTreeSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
}

func interactiveSignalExitCode(sig os.Signal) int {
	switch sig {
	case os.Interrupt:
		return 130
	case syscall.SIGHUP:
		return 129
	case syscall.SIGTERM:
		return 143
	default:
		return 1
	}
}
