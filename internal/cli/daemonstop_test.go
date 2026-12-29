package cli

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

// stoppable starts fd and returns a function that stops serving (removing
// the socket), as a real daemon does after daemon.shutdown.
func (fd *fakeDaemon) startStoppable() func() {
	ln, err := ipc.Listen(fd.sock)
	if err != nil {
		fd.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { fd.srv.Serve(ctx, ln); close(done) }()
	fd.t.Cleanup(func() { cancel(); <-done })
	return cancel
}

func TestDaemonStopUsesShutdownAndWaitsForSocket(t *testing.T) {
	fd := newFakeDaemon(t)
	fd.reply(ipc.MethodStatus, ipc.GateAllowWhenKilled, ipc.StatusResult{})
	var stop func()
	fd.handle(ipc.MethodDaemonShutdown, ipc.GateAllowWhenKilled, func(*ipc.ConnState, json.RawMessage) (any, error) {
		time.AfterFunc(200*time.Millisecond, stop)
		return nil, nil
	})
	stop = fd.startStoppable()
	r := fd.run(nil, "daemon", "stop")
	if r.code != 0 || r.stdout != "Daemon stopped.\n" {
		t.Fatalf("%d %q %q", r.code, r.stdout, r.stderr)
	}
	if got := strings.Join(fd.methods(), ","); got != "status,daemon.shutdown" {
		t.Fatalf("calls %s", got)
	}
	if ipc.Reachable(fd.sock) {
		t.Fatal("stop returned while the daemon still answered")
	}
}

// The daemon closes its socket and removes its pid file before its process
// ends. On Windows stop waits for the process, whose files are locked until
// then, and never signals it. The connection names it for certain; the pid file,
// which may be left from another daemon, only stands in for that.
func TestDaemonStopWaitsForALingeringProcess(t *testing.T) {
	for _, from := range []string{"pid file", "connection", "connection and an old pid file"} {
		t.Run(from, func(t *testing.T) { testStopWaitsForALingeringProcess(t, from != "connection", from != "pid file") })
	}
}

// callerWithPID knows the daemon's process, as a pipe on Windows does.
type callerWithPID struct {
	Caller
	pid int
}

func (c callerWithPID) ServerPID() (int, bool) { return c.pid, true }

func testStopWaitsForALingeringProcess(t *testing.T, hasPIDFile, knowsPID bool) {
	fd := newFakeDaemon(t)
	fd.reply(ipc.MethodStatus, ipc.GateAllowWhenKilled, ipc.StatusResult{})
	proc := idleProcess(t)
	pidFile := proc.recordIn(t, fd)
	if !hasPIDFile {
		if err := os.Remove(pidFile); err != nil {
			t.Fatal(err)
		}
	} else if knowsPID {
		old := idleProcess(t)
		old.recordIn(t, fd)
		old.end()
		<-old.exited
	}
	env, _, _ := fd.env(&fakePrompter{}, "")
	dial := env.Dial
	env.Dial = func(ctx context.Context) (Caller, error) {
		c, err := dial(ctx)
		if err != nil || !knowsPID {
			return c, err
		}
		return callerWithPID{c, proc.cmd.Process.Pid}, nil
	}
	var stop func()
	fd.handle(ipc.MethodDaemonShutdown, ipc.GateAllowWhenKilled, func(*ipc.ConnState, json.RawMessage) (any, error) {
		time.AfterFunc(50*time.Millisecond, func() {
			os.Remove(pidFile)
			stop()
			time.AfterFunc(300*time.Millisecond, proc.end)
		})
		return nil, nil
	})
	stop = fd.startStoppable()
	if stopped, err := stopDaemonOn(context.Background(), env, "windows"); err != nil || !stopped {
		t.Fatalf("stopped %v, %v", stopped, err)
	}
	if !processGone(proc.cmd.Process.Pid) {
		t.Fatal("stop returned while the daemon's process still ran")
	}
	<-proc.exited
	if code := proc.cmd.ProcessState.ExitCode(); code != 0 {
		t.Fatalf("the process was ended from outside: %v", proc.cmd.ProcessState)
	}
}

func TestDaemonStopTimesOut(t *testing.T) {
	old := stopWait
	stopWait = 300 * time.Millisecond
	t.Cleanup(func() { stopWait = old })
	fd := newFakeDaemon(t)
	fd.reply(ipc.MethodStatus, ipc.GateAllowWhenKilled, ipc.StatusResult{})
	fd.reply(ipc.MethodDaemonShutdown, ipc.GateAllowWhenKilled, nil) // says yes, never stops
	fd.start()
	r := fd.run(nil, "daemon", "stop")
	if r.code == 0 || !strings.Contains(r.stderr, "did not stop") {
		t.Fatalf("%d %q %q", r.code, r.stdout, r.stderr)
	}
}

func TestDaemonStopWithoutSocketSignalsNothing(t *testing.T) {
	fd := newFakeDaemon(t)
	proc := idleProcess(t)
	proc.recordIn(t, fd)
	if r := fd.run(nil, "daemon", "stop"); r.stdout != "Daemon is not running.\n" {
		t.Fatalf("%q %q", r.stdout, r.stderr)
	}
	proc.end()
	<-proc.exited
	if code := proc.cmd.ProcessState.ExitCode(); code != 0 {
		t.Fatalf("a process named only by the pid file was signalled: %v", proc.cmd.ProcessState)
	}
}
