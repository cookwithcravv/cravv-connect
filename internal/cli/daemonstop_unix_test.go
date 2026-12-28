//go:build unix

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

func TestDaemonStopFallsBackToPIDWhenShutdownUnsupported(t *testing.T) {
	fd := newFakeDaemon(t)
	fd.reply(ipc.MethodStatus, ipc.GateAllowWhenKilled, ipc.StatusResult{})
	fd.start() // an older daemon: no daemon.shutdown method
	proc := exec.Command("sleep", "30")
	if err := proc.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { proc.Wait(); close(exited) }()
	t.Cleanup(func() { proc.Process.Kill() })
	os.WriteFile(filepath.Join(fd.home, "daemon.pid"), []byte(strconv.Itoa(proc.Process.Pid)), 0o600)
	r := fd.run(nil, "daemon", "stop")
	if r.code != 0 || r.stdout != "Daemon stopped.\n" {
		t.Fatalf("%d %q %q", r.code, r.stdout, r.stderr)
	}
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("pid fallback did not signal the process")
	}
	if proc.ProcessState == nil || proc.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
		t.Fatalf("process state %v", proc.ProcessState)
	}
}
