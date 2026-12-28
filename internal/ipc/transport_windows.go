package ipc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

const (
	pipePrefix = `\\.\pipe\`
	// pipeBuffer is how much one side can write before the other reads.
	// Without it every write waits for the reader.
	pipeBuffer = 64 << 10
	// dialWait limits how long dial waits for a pipe that exists but does not
	// accept. A daemon accepts again within milliseconds.
	dialWait = 5 * time.Second
)

// selfSID is the user this process runs as; a variable so tests can pretend
// to be someone else.
var selfSID = func() (*windows.SID, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("ipc: current user: %w", err)
	}
	return tu.User.Sid, nil
}

// listen creates the pipe with the current user as its owner and as the only
// one with access. go-winio creates the first instance exclusively
// (FILE_CREATE), so the name cannot already be in someone else's hands, and
// every instance refuses clients from other machines
// (FILE_PIPE_REJECT_REMOTE_CLIENTS).
func listen(path string) (net.Listener, error) {
	if !strings.HasPrefix(path, pipePrefix) {
		return nil, fmt.Errorf("ipc: %q is not a named pipe", path)
	}
	sid, err := selfSID()
	if err != nil {
		return nil, err
	}
	ln, err := winio.ListenPipe(path, &winio.PipeConfig{
		SecurityDescriptor: "O:" + sid.String() + "D:P(A;;GA;;;" + sid.String() + ")",
		InputBufferSize:    pipeBuffer,
		OutputBufferSize:   pipeBuffer,
	})
	if err == nil {
		return ln, nil
	}
	// The name is taken: by a daemon of this user, or by someone else.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c, derr := dial(ctx, path)
	switch {
	case derr == nil:
		c.Close()
		return nil, ErrAlreadyRunning
	case errors.Is(derr, errForeignPipe):
		return nil, derr
	case errors.Is(derr, context.DeadlineExceeded): // it exists, but is busy
		return nil, ErrAlreadyRunning
	}
	return nil, fmt.Errorf("ipc: listen: %w", err)
}

// dial connects to the pipe and checks who owns it before the caller can
// write a byte: any user may create a pipe under a free name, and the caller
// may be about to send the password.
func dial(ctx context.Context, path string) (net.Conn, error) {
	if !strings.HasPrefix(path, pipePrefix) {
		return nil, fmt.Errorf("ipc: %q is not a named pipe", path)
	}
	self, err := selfSID()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, dialWait)
	defer cancel()
	// go-winio connects at the anonymous level, so the other side can never
	// act as this user.
	c, err := winio.DialPipeContext(ctx, path)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return nil, errForeignPipe // this user has access to its own pipes
	}
	if err != nil {
		return nil, err
	}
	if err := checkPipeOwner(c, self); err != nil {
		c.Close()
		return nil, err
	}
	return &clientPipe{c}, nil
}

func checkPipeOwner(c net.Conn, want *windows.SID) error {
	h, ok := pipeHandle(c)
	if !ok {
		return errNoPeerProcess
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("ipc: read the pipe's owner: %w", err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("ipc: read the pipe's owner: %w", err)
	}
	if owner == nil || !owner.Equals(want) {
		return errForeignPipe
	}
	return nil
}

// clientPipe closes itself when the daemon has gone. Windows keeps a pipe's
// name in use while anyone holds an end of it, so a client that only noticed
// the end but stayed open would keep the next daemon from starting.
type clientPipe struct{ net.Conn }

func (c *clientPipe) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if errors.Is(err, io.EOF) {
		c.Conn.Close()
	}
	return n, err
}

func pipeHandle(c net.Conn) (windows.Handle, bool) {
	if cp, ok := c.(*clientPipe); ok {
		c = cp.Conn
	}
	f, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return 0, false
	}
	return windows.Handle(f.Fd()), true
}

// peerPID returns the PID of the process that opened the pipe.
func peerPID(c net.Conn) (int, error) {
	h, ok := pipeHandle(c)
	if !ok {
		return -1, errNoPeerProcess
	}
	var pid uint32
	if err := windows.GetNamedPipeClientProcessId(h, &pid); err != nil {
		return -1, err
	}
	return int(pid), nil
}

// verifyPeer accepts a connection only from a process of the daemon's own
// user. The pipe's access list says the same already; this is a second check,
// as on Unix. A process whose user cannot be read is refused.
func verifyPeer(c net.Conn) error {
	self, err := selfSID()
	if err != nil {
		return err
	}
	pid, err := peerPID(c)
	if err != nil {
		return fmt.Errorf("ipc: read the client's process: %w", err)
	}
	peer, err := processUser(uint32(pid))
	if err != nil {
		return fmt.Errorf("ipc: read the user of process %d: %w", pid, err)
	}
	if !peer.Equals(self) {
		return fmt.Errorf("ipc: connection from user %s refused (daemon runs as %s)", peer, self)
	}
	return nil
}

func processUser(pid uint32) (*windows.SID, error) {
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(p)
	var t windows.Token
	if err := windows.OpenProcessToken(p, windows.TOKEN_QUERY, &t); err != nil {
		return nil, err
	}
	defer t.Close()
	tu, err := t.GetTokenUser()
	if err != nil {
		return nil, err
	}
	return tu.User.Sid, nil
}
