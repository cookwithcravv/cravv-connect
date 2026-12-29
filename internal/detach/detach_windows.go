// Package detach starts programs that outlive the process that starts them.
package detach

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// detach makes cmd run without a window and in a process group of its own, so
// it outlives this process and its terminal, and Ctrl+C there does not reach it.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP,
	}
}

// Start detaches and starts cmd. It returns the command to wait for.
//
// Agents and terminals often run commands in a job, and Windows ends all of a
// job's processes with it. So the process first asks to leave the job. A job
// may forbid that; then the process starts inside it, which still works for as
// long as the job lasts.
func Start(cmd *exec.Cmd) (*exec.Cmd, error) {
	detach(cmd)
	// A Cmd starts only once, so the second attempt needs its own.
	inJob := &exec.Cmd{
		Path: cmd.Path, Args: cmd.Args, Env: cmd.Env, Dir: cmd.Dir, Err: cmd.Err,
		Stdin: cmd.Stdin, Stdout: cmd.Stdout, Stderr: cmd.Stderr,
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_BREAKAWAY_FROM_JOB
	err := cmd.Start()
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		detach(inJob)
		cmd, err = inJob, inJob.Start()
	}
	// Leaving one job can still leave the process in one around it.
	if err == nil && inAnyJob(cmd.Process.Pid) {
		fmt.Fprintln(os.Stderr, JobNotice)
	}
	return cmd, err
}

// JobNotice does not say "will": not every job ends its processes.
const JobNotice = "Note: the background process may stop when this terminal or agent closes."

var procIsProcessInJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")

// inAnyJob reports whether the process with this pid runs in a job.
func inAnyJob(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var in int32
	ok, _, _ := procIsProcessInJob.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&in)))
	return ok != 0 && in != 0
}
