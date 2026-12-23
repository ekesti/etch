//go:build windows

package devcmd

import (
	"net"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	childJobsMu sync.Mutex
	childJobs   = make(map[*exec.Cmd]windows.Handle)
)

func configureChildCmd(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP,
	}
}

// attachChildProcess assigns cmd to a Windows Job Object configured with
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE so the entire child process tree is killed
// on termination or if the supervisor exits unexpectedly.
func attachChildProcess(cmd *exec.Cmd) func() {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return func() {}
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return func() {}
	}

	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return func() {}
	}

	procHandle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return func() {}
	}
	err = windows.AssignProcessToJobObject(job, procHandle)
	_ = windows.CloseHandle(procHandle)
	if err != nil {
		_ = windows.CloseHandle(job)
		return func() {}
	}

	childJobsMu.Lock()
	childJobs[cmd] = job
	childJobsMu.Unlock()

	return func() {
		releaseChildJob(cmd)
	}
}

func takeChildJob(cmd *exec.Cmd) windows.Handle {
	if cmd == nil {
		return 0
	}
	childJobsMu.Lock()
	job := childJobs[cmd]
	if job != 0 {
		delete(childJobs, cmd)
	}
	childJobsMu.Unlock()
	return job
}

func releaseChildJob(cmd *exec.Cmd) {
	if job := takeChildJob(cmd); job != 0 {
		_ = windows.CloseHandle(job)
	}
}

func cancelProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if job := takeChildJob(cmd); job != 0 {
		if err := windows.TerminateJobObject(job, 1); err != nil {
			_ = cmd.Process.Kill()
		}
		_ = windows.CloseHandle(job)
		return
	}
	_ = cmd.Process.Kill()
}

func reapProcessGroup(_ int) {}

func unlinkUnixSocket(_ string) {}

func terminateProcess(cmd *exec.Cmd, waitExit func(time.Duration) bool, grace time.Duration) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if job := takeChildJob(cmd); job != 0 {
		if err := windows.TerminateJobObject(job, 1); err != nil {
			_ = cmd.Process.Kill()
		}
		_ = windows.CloseHandle(job)
		_ = waitExit(grace)
		return
	}
	_ = cmd.Process.Kill()
	_ = waitExit(grace)
}

func defaultControlAddr(_ string) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "127.0.0.1:49321"
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}
