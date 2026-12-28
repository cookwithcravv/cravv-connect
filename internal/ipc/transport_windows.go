package ipc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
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
	// listenWait is how long listen waits for a name nobody answers at.
	listenWait = 2 * time.Second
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
	for deadline := time.Now().Add(listenWait); ; time.Sleep(10 * time.Millisecond) {
		ln, err := winio.ListenPipe(path, &winio.PipeConfig{
			SecurityDescriptor: "O:" + sid.String() + "D:P(A;;GA;;;" + sid.String() + ")",
			InputBufferSize:    pipeBuffer,
			OutputBufferSize:   pipeBuffer,
		})
		if err == nil {
			return ln, nil
		}
		// The name is taken: by a daemon of this user, or by someone else.
		if err := whoHolds(path); err != nil {
			return nil, err
		}
		// Nobody answers: the last daemon's pipe is just going away.
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("ipc: listen: %w", err)
		}
	}
}

// whoHolds returns ErrAlreadyRunning, ErrNoAnswer or errForeignPipe when
// someone holds path, and nil when nobody does.
func whoHolds(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c, err := dial(ctx, path)
	switch {
	case err == nil:
		c.Close()
		return ErrAlreadyRunning
	case errors.Is(err, errForeignPipe), errors.Is(err, ErrNoAnswer):
		return err
	}
	return nil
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
	switch {
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return nil, errPipeDenied{}
	case errors.Is(err, context.DeadlineExceeded): // it exists, but every instance is busy
		return nil, fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	if err != nil {
		return nil, err
	}
	if err := checkPipeOwner(c, self); err != nil {
		c.Close()
		return nil, err
	}
	return &clientPipe{Conn: c, path: path, moreRights: moreRightsThanServer(c)}, nil
}

// errPipeDenied: this process may not open the pipe. It counts as another
// user's, since a user's normal programs may open the user's own pipes. But a
// sandbox can take that right from a program of the same user.
type errPipeDenied struct{}

func (errPipeDenied) Error() string {
	return "Windows does not let this program use cravv-connect's local connection: " +
		"the connection belongs to another user, or this program runs in a sandbox"
}

func (errPipeDenied) Unwrap() error { return errForeignPipe }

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

// clientPipe is the client's end of the pipe. It remembers what refused needs.
type clientPipe struct {
	net.Conn
	path       string
	moreRights bool // this process is elevated and the daemon is not
	answered   atomic.Bool
}

// refused explains a connection that ended: a daemon without administrator
// rights may not read the user of a process that has them (verifyPeer), so it
// closes the connection before it answers anything. A daemon that stopped in
// that moment looks the same, except that it is gone now.
func (c *clientPipe) refused() error {
	if !c.moreRights || c.answered.Load() || !Reachable(c.path) {
		return nil
	}
	return ErrOtherRights
}

// moreRightsThanServer reports whether this process has administrator rights
// and the pipe's server process does not.
func moreRightsThanServer(c net.Conn) bool {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return false
	}
	h, ok := pipeHandle(c)
	if !ok {
		return false
	}
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(h, &pid); err != nil {
		return false
	}
	t, err := processToken(pid)
	if err != nil {
		return false
	}
	defer t.Close()
	return !t.IsElevated()
}

func (c *clientPipe) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.answered.Store(true)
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

func processToken(pid uint32) (windows.Token, error) {
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, fmt.Errorf("open process: %w", err)
	}
	defer windows.CloseHandle(p)
	var t windows.Token
	if err := windows.OpenProcessToken(p, windows.TOKEN_QUERY, &t); err != nil {
		return 0, fmt.Errorf("open token: %w", err)
	}
	return t, nil
}

func processUser(pid uint32) (*windows.SID, error) {
	t, err := processToken(pid)
	if err != nil {
		return nil, err
	}
	defer t.Close()
	tu, err := t.GetTokenUser()
	if err != nil {
		return nil, err
	}
	return tu.User.Sid, nil
}
