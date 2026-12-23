//go:build !windows

package devcmd

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCLI08RunCancellableCmdKillsProcessTree(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cmd := exec.Command("sh", "-c", `sleep 60 & echo $! > "$1"; wait`, "sh", pidFile)
	doneCh := make(chan error, 1)
	go func() {
		_, err := runCancellableCmd(ctx, cmd)
		doneCh <- err
	}()

	// Wait until the shell has spawned the background sleep grandchild and recorded its PID.
	var grandchildPID int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(pidFile); err == nil {
			if p, perr := strconv.Atoi(strings.TrimSpace(string(raw))); perr == nil && p > 0 {
				grandchildPID = p
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if grandchildPID == 0 {
		cancel()
		t.Fatal("timed out waiting for grandchild PID")
	}

	cancelStart := time.Now()
	cancel()
	select {
	case err := <-doneCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runCancellableCmd did not terminate promptly on cancel")
	}
	if dur := time.Since(cancelStart); dur > 2*time.Second {
		t.Fatalf("cancel took too long: %s", dur)
	}

	// Verify the grandchild in the process group was also killed.
	dead := false
	killDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(killDeadline) {
		if err := syscall.Kill(grandchildPID, 0); errors.Is(err, syscall.ESRCH) {
			dead = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !dead {
		_ = syscall.Kill(grandchildPID, syscall.SIGKILL)
		t.Fatalf("grandchild pid %d survived process-tree cancellation", grandchildPID)
	}
}

func TestCLI08ReapProcessGroupKillsOrphanedGrandchild(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "orphan.pid")

	// Direct child spawns a long-lived grandchild and exits immediately (status 0).
	cmd := exec.Command("sh", "-c", `sleep 60 & echo $! > "$1"`, "sh", pidFile)
	configureChildCmd(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start shell: %v", err)
	}
	pgid := cmd.Process.Pid
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait direct parent: %v", err)
	}

	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("read orphan pid: %v", err)
	}
	orphanPID, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || orphanPID <= 0 {
		t.Fatalf("invalid orphan pid %q: %v", string(raw), err)
	}
	defer func() { _ = syscall.Kill(orphanPID, syscall.SIGKILL) }()

	if err := syscall.Kill(orphanPID, 0); err != nil {
		t.Fatalf("expected orphan grandchild %d to be alive before reap, err=%v", orphanPID, err)
	}

	reapProcessGroup(pgid)

	dead := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(orphanPID, 0); errors.Is(err, syscall.ESRCH) {
			dead = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !dead {
		t.Fatalf("orphan grandchild %d survived reapProcessGroup(%d)", orphanPID, pgid)
	}

	// Re-invoking reapProcessGroup when group is already gone must fast-path immediately.
	fastStart := time.Now()
	reapProcessGroup(pgid)
	if dur := time.Since(fastStart); dur > 100*time.Millisecond {
		t.Fatalf("expected fast ESRCH path for empty process group, took %s", dur)
	}
}

func TestCLI08UnlinkUnixSocketSafety(t *testing.T) {
	t.Parallel()

	// Use short /tmp prefix to stay well within macOS 104-byte sun_path limit.
	tmpDir, err := os.MkdirTemp("/tmp", "etch-cli08-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })

	sockPath := filepath.Join(tmpDir, "dev.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix socket: %v", err)
	}
	// Close listener without unlinking if platform leaves socket, or keep socket node for test.
	// net.UnixListener.SetUnlinkOnClose(false) ensures the socket file remains to test unlinkUnixSocket.
	if uln, ok := ln.(*net.UnixListener); ok {
		uln.SetUnlinkOnClose(false)
	}
	_ = ln.Close()

	if _, err := os.Lstat(sockPath); err != nil {
		t.Fatalf("expected unix socket node at %s: %v", sockPath, err)
	}
	unlinkUnixSocket("unix://" + sockPath)
	if _, err := os.Lstat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("expected unlinkUnixSocket to remove socket %s, err=%v", sockPath, err)
	}

	// Regular files must NEVER be unlinked by unlinkUnixSocket.
	regFile := filepath.Join(tmpDir, "regular.txt")
	if err := os.WriteFile(regFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	unlinkUnixSocket(regFile)
	if _, err := os.Lstat(regFile); err != nil {
		t.Fatalf("unlinkUnixSocket unexpectedly removed regular file %s: %v", regFile, err)
	}

	// TCP addresses are no-ops.
	unlinkUnixSocket("tcp://127.0.0.1:41999")
}
