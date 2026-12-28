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

// ErrNoAnswer is returned when something holds the daemon's local connection
// but does not accept. Most likely that is a daemon that is starting, or one
// that hangs. Whose it is stays unknown: the owner can be checked only once
// connected, so it may be another user's program too. Nothing was sent to it.
// It happens only on Windows; a unix socket queues the client.
var ErrNoAnswer = errors.New("cravv-connect's local connection exists, but nothing answers on it")

// ErrForeignPipe is returned by Dial and Listen when a program of another user
// holds the daemon's pipe name. It happens only on Windows, where anyone can
// create a pipe under any free name.
var ErrForeignPipe = errors.New("another user's program holds the name of cravv-connect's local connection; " +
	"nothing was sent to it")

// ErrNoAccess is returned when Windows does not let this process open the pipe.
// It counts as ErrForeignPipe, since a user's normal programs may open the
// user's own pipes. But a sandbox can take that right from one of them.
var ErrNoAccess error = noAccess{}

type noAccess struct{}

func (noAccess) Error() string {
	return "Windows does not let this program use cravv-connect's local connection: " +
		"the connection belongs to another user, or this program runs in a sandbox"
}

func (noAccess) Unwrap() error { return ErrForeignPipe }

// ErrOtherRights is returned by Call when this process has administrator
// rights and the daemon does not, and the daemon closed the connection without
// an answer: Windows does not tell it whose process this is. The daemon runs.
// It happens only on Windows.
var ErrOtherRights = errors.New("the daemon is running without administrator rights and cannot check a program that has them: " +
	"run this command again in a normal terminal, not as administrator")

// Listen opens the daemon's local connection at path (config.SocketPath): a
// unix socket, or a named pipe on Windows. Only the current user can connect.
// It returns ErrAlreadyRunning when a live daemon already answers there, and
// ErrNoAnswer when something holds the place without answering.
func Listen(path string) (net.Listener, error) { return listen(path) }

// Reachable reports whether a daemon of this user accepts a connection at path
// within a second. False does not mean that no daemon runs: it may be starting
// or hanging, or another user's program may hold the place. It says nothing
// about whether the daemon would serve this process (see ErrOtherRights).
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
