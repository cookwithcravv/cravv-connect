package config

import (
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestSocketPathPerHome(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	if SocketPath(a) == SocketPath(b) {
		t.Fatalf("two homes share %s", SocketPath(a))
	}
	if SocketPath(a) != SocketPath(a) {
		t.Fatal("the path of one home changes")
	}
	if runtime.GOOS != "windows" {
		if got, want := SocketPath(a), filepath.Join(a, "daemon.sock"); got != want {
			t.Fatalf("SocketPath = %s, want %s", got, want)
		}
		return
	}
	if !regexp.MustCompile(`^\\\\\.\\pipe\\cravv-connect-[0-9a-f]{32}$`).MatchString(SocketPath(a)) {
		t.Fatalf("SocketPath = %s", SocketPath(a))
	}
	if SocketPath(strings.ToUpper(a)) != SocketPath(a) {
		t.Fatal("letter case changes the pipe name")
	}
}

func TestPipePath(t *testing.T) {
	const sid = "S-1-5-21-1-2-3-1001"
	// printf 'S-1-5-21-1-2-3-1001\0c:\\users\\a\\.cravv-connect' | shasum -a 256 | cut -c1-32
	if got, want := pipePath(sid, `C:\Users\A\.cravv-connect`), `\\.\pipe\cravv-connect-952cf2a28ab8a9926fa76a702ef5ad1e`; got != want {
		t.Fatalf("pipePath = %s, want %s", got, want)
	}
	if pipePath(sid, "x") == pipePath(sid+"2", "x") {
		t.Fatal("two users share a pipe name")
	}
}
