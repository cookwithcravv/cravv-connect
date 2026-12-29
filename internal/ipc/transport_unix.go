//go:build unix

package ipc

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"github.com/cookwithcravv/cravv-connect/internal/privfile"
)

func dial(ctx context.Context, socketPath string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", socketPath)
}

// listen creates the socket directory (0700), removes a stale socket left by a
// crashed daemon, listens, and sets the socket file to 0600. It refuses to
// remove anything at the path that is not a socket.
func listen(socketPath string) (net.Listener, error) {
	if err := privfile.MkdirAll(filepath.Dir(socketPath)); err != nil {
		return nil, err
	}
	if fi, err := os.Lstat(socketPath); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("refusing to replace %s: not a socket", socketPath)
		}
		if Reachable(socketPath) {
			return nil, ErrAlreadyRunning
		}
		if err := os.Remove(socketPath); err != nil {
			return nil, fmt.Errorf("remove stale socket: %w", err)
		}
	}
	ln, err := net.Listen("unix", socketPath)
	if err != nil {
		return nil, err
	}
	if err := privfile.Protect(socketPath); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// serverPID: only Windows needs it.
func serverPID(net.Conn) (int, bool) { return 0, false }
