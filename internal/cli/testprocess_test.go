package cli

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

const envIdle = "CRAVV_TEST_IDLE"

// TestIdleHelper is not a test: it is the process idleProcess starts.
func TestIdleHelper(t *testing.T) {
	if os.Getenv(envIdle) == "1" {
		io.Copy(io.Discard, os.Stdin)
	}
}

// idle is a process that does nothing until end is called, on every system.
type idle struct {
	cmd    *exec.Cmd
	stdin  io.Closer
	exited chan struct{} // closed when it has ended and was reaped
}

func idleProcess(t *testing.T) *idle {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestIdleHelper$")
	cmd.Env = append(os.Environ(), envIdle+"=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &idle{cmd: cmd, stdin: in, exited: make(chan struct{})}
	go func() { cmd.Wait(); close(p.exited) }()
	t.Cleanup(func() { cmd.Process.Kill(); <-p.exited })
	return p
}

// end lets the process exit by itself, with code 0.
func (p *idle) end() { p.stdin.Close() }

// recordIn names the process in fd's pid file.
func (p *idle) recordIn(t *testing.T, fd *fakeDaemon) string {
	t.Helper()
	pf := filepath.Join(fd.home, "daemon.pid")
	if err := os.WriteFile(pf, []byte(strconv.Itoa(p.cmd.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	return pf
}
