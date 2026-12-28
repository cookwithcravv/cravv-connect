// Package detach starts programs that outlive the process that starts them.
package detach

import (
	"errors"
	"os/exec"
	"syscall"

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
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return cmd, err
	}
	detach(inJob)
	return inJob, inJob.Start()
}
