//go:build !windows

package devcmd

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func configureChildCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func attachChildProcess(_ *exec.Cmd) func() {
	return func() {}
}

func cancelProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

func reapProcessGroup(pid int) {
	if pid <= 0 {
		return
	}
	if err := syscall.Kill(-pid, 0); errors.Is(err, syscall.ESRCH) {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(-pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}

func unlinkUnixSocket(addr string) {
	p := strings.TrimSpace(addr)
	p = strings.TrimPrefix(p, "unix://")
	if p == "" || strings.HasPrefix(p, "tcp://") {
		return
	}
	if fi, err := os.Lstat(p); err == nil && fi.Mode()&os.ModeSocket != 0 {
		_ = os.Remove(p)
	}
}

func terminateProcess(cmd *exec.Cmd, waitExit func(time.Duration) bool, grace time.Duration) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	if waitExit(grace) {
		reapProcessGroup(pid)
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = waitExit(grace)
	reapProcessGroup(pid)
}

func defaultControlAddr(workDir string) string {
	sum := sha256.Sum256([]byte(workDir))
	tag := hex.EncodeToString(sum[:4])
	// Keep path short under /tmp so Darwin's 104-byte sun_path limit is never exceeded.
	return filepath.Join("/tmp", "etch-dev-"+tag+".sock")
}
