//go:build unix && !darwin && !linux

package ipc

import (
	"errors"
	"net"
)

// peerUID is not implemented here: of the Unix systems cravv-connect
// supports macOS and Linux only, and on others every connection is refused.
func peerUID(net.Conn) (int, error) {
	return -1, errors.New("peer credentials are not supported on this OS")
}

func peerPID(net.Conn) (int, error) {
	return -1, errors.New("peer credentials are not supported on this OS")
}
