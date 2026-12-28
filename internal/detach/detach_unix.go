//go:build unix

// Package detach starts programs that outlive the process that starts them.
package detach

import (
	"os/exec"
	"syscall"
)

// Start starts cmd in a session of its own, so it outlives this process and
// its terminal. It returns the command to wait for.
func Start(cmd *exec.Cmd) (*exec.Cmd, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd, cmd.Start()
}
