package config

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
)

// SocketPath is where the daemon that keeps its state in home listens:
// home/daemon.sock, or on Windows a named pipe whose name depends on the user
// and on home, so daemons with different state folders never meet.
func SocketPath(home string) string { return socketPath(home) }

// pipePath builds the Windows pipe name. Anyone can list pipe names, so the
// user and the folder go in as a hash. Windows ignores letter case in paths.
func pipePath(sid, home string) string {
	sum := sha256.Sum256([]byte(sid + "\x00" + strings.ToLower(filepath.Clean(home))))
	return `\\.\pipe\cravv-connect-` + hex.EncodeToString(sum[:16])
}
