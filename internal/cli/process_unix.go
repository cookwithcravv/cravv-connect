//go:build unix

package cli

import (
	"errors"
	"os/exec"
	"syscall"
)

// detach makes cmd run in a session of its own, so it outlives this process
// and its terminal.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// startDetached detaches and starts cmd. It returns the command to wait for.
func startDetached(cmd *exec.Cmd) (*exec.Cmd, error) {
	detach(cmd)
	return cmd, cmd.Start()
}

// processGone reports whether no process has this pid.
func processGone(pid int) bool {
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// terminatePID asks a process to exit. One that is gone already is not an error.
func terminatePID(pid int) error {
	if err := syscall.Kill(pid, syscall.SIGTERM); !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}
