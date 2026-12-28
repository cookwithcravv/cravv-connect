package ipc

import (
	"context"
	"errors"
	"net"
	"time"
)

// ErrAlreadyRunning is returned by Listen when a live daemon owns the socket.
var ErrAlreadyRunning = errors.New("daemon already running")

// errNoPeerProcess is peerPID's answer for a connection that is neither a
// unix socket nor a named pipe (an in-process net.Pipe): it has no peer process.
var errNoPeerProcess = errors.New("not a socket or named pipe")

// errForeignPipe is returned when a program of another user holds the
// daemon's pipe name. It happens only on Windows, where anyone can create a
// pipe under any free name.
var errForeignPipe = errors.New("another user's program holds the name of cravv-connect's local connection; " +
	"nothing was sent to it")

// Listen opens the daemon's local connection at path (config.SocketPath): a
// unix socket, or a named pipe on Windows. Only the current user can connect.
// It returns ErrAlreadyRunning when a live daemon already listens there.
func Listen(path string) (net.Listener, error) { return listen(path) }

// Reachable reports whether a daemon of this user answers at path.
func Reachable(path string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c, err := dial(ctx, path)
	if err != nil {
		return false
	}
	c.Close()
	return true
}
