//go:build unix

package cli

import (
	"encoding/json"
	"errors"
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

// In a container whose first process does not reap, a stopped daemon stays a
// zombie: its pid exists for good. Only the socket says that it stopped.
func TestDaemonStopIgnoresAZombie(t *testing.T) {
	fd := newFakeDaemon(t)
	fd.reply(ipc.MethodStatus, ipc.GateAllowWhenKilled, ipc.StatusResult{})
	zombie := exec.Command("true")
	if err := zombie.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { zombie.Wait() }) // reaped only now
	pid := zombie.Process.Pid
	os.WriteFile(filepath.Join(fd.home, "daemon.pid"), []byte(strconv.Itoa(pid)), 0o600)
	var stop func()
	fd.handle(ipc.MethodDaemonShutdown, ipc.GateAllowWhenKilled, func(*ipc.ConnState, json.RawMessage) (any, error) {
		time.AfterFunc(50*time.Millisecond, stop)
		return nil, nil
	})
	stop = fd.startStoppable()
	start := time.Now()
	r := fd.run(nil, "daemon", "stop")
	if r.code != 0 || r.stdout != "Daemon stopped.\n" || time.Since(start) > 5*time.Second {
		t.Fatalf("%d %q %q after %v", r.code, r.stdout, r.stderr, time.Since(start))
	}
	if _, err := os.Stat(fd.sock); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stop returned before the socket was gone: %v", err)
	}
	if processGone(pid) {
		t.Fatal("the process was reaped, so this test shows nothing")
	}
}
