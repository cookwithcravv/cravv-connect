//go:build unix

package privfile

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func wantMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != want {
		t.Fatalf("%s has mode %o, want %o", path, got, want)
	}
}

func TestModes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	if err := MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	wantMode(t, dir, 0o700)
	wantMode(t, filepath.Dir(dir), 0o700)
	p := filepath.Join(dir, "f")
	if err := WriteFile(p, []byte("x")); err != nil {
		t.Fatal(err)
	}
	wantMode(t, p, 0o600)

	sub := filepath.Join(dir, "sub")
	if err := Mkdir(sub); err != nil {
		t.Fatal(err)
	}
	wantMode(t, sub, 0o700)

	os.Chmod(dir, 0o755)
	os.Chmod(p, 0o644)
	// EnsureDir and OpenFile leave what is already there alone, as the
	// callers that never tightened anything rely on.
	if err := EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	wantMode(t, dir, 0o755)
	f, err := OpenFile(p, os.O_WRONLY)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	wantMode(t, p, 0o644)
	if err := ProtectOpen(f); err != nil {
		t.Fatal(err)
	}
	wantMode(t, p, 0o600)

	os.Chmod(p, 0o644)
	if err := Protect(p); err != nil {
		t.Fatal(err)
	}
	wantMode(t, p, 0o600)
	if err := MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	wantMode(t, dir, 0o700)
	os.Chmod(dir, 0o755)
	if err := Protect(dir); err != nil {
		t.Fatal(err)
	}
	wantMode(t, dir, 0o700)
}

// Review focus: the wake file is checked on the descriptor that is read
// (opened with O_NOFOLLOW, then fstat), so swapping the path for a symlink
// or a FIFO between a check and the open does not work.
func TestOpenOwnedChecksTheOpenedFile(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		f, err := OpenOwned(fifo)
		if f != nil {
			f.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("fifo: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("opening a FIFO blocked")
	}
	loose := filepath.Join(dir, "loose")
	os.WriteFile(loose, []byte("token"), 0o600)
	os.Chmod(loose, 0o640)
	if _, err := OpenOwned(loose); err == nil ||
		err.Error() != "wake file "+loose+" can be read by other users (mode 640); it must be 0600" {
		t.Fatalf("group-readable: %v", err)
	}
}
