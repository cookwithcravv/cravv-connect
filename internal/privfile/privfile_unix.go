//go:build unix

package privfile

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

const (
	fileMode = 0o600
	dirMode  = 0o700
)

// MkdirAll creates dir and missing parents private, and tightens dir if it
// exists.
func MkdirAll(dir string) error {
	if err := EnsureDir(dir); err != nil {
		return err
	}
	return os.Chmod(dir, dirMode)
}

// EnsureDir creates dir and missing parents private. An existing dir keeps
// its mode.
func EnsureDir(dir string) error { return os.MkdirAll(dir, dirMode) }

// Mkdir creates dir private. It is an error if dir exists.
func Mkdir(dir string) error { return os.Mkdir(dir, dirMode) }

// OpenFile is os.OpenFile for a private file.
func OpenFile(path string, flag int) (*os.File, error) {
	return os.OpenFile(path, flag, fileMode)
}

// Protect tightens an existing file or folder.
func Protect(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		return os.Chmod(path, dirMode)
	}
	return os.Chmod(path, fileMode)
}

// ProtectOpen tightens a file OpenFile returned, even if it was renamed since.
func ProtectOpen(f *os.File) error { return f.Chmod(fileMode) }

// OpenOwned opens the wake file at path only if it is a regular file (not a
// symlink) owned by this user and closed to group and others. The checks run
// on the opened descriptor, so the path cannot be swapped between a check and
// the open: O_NOFOLLOW refuses a symlink, O_NONBLOCK keeps a FIFO from
// blocking the open, and fstat looks at what was actually opened.
func OpenOwned(path string) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if errors.Is(err, syscall.ELOOP) {
		return nil, fmt.Errorf("wake file %s is a symbolic link", path)
	}
	if err != nil {
		return nil, fmt.Errorf("wake file: %w", &os.PathError{Op: "open", Path: path, Err: err})
	}
	if err := checkOwnedFD(fd, path); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

// checkOwnedFD checks the opened wake file and makes it blocking again.
func checkOwnedFD(fd int, path string) error {
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return fmt.Errorf("wake file: %w", err)
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG {
		return fmt.Errorf("wake file %s is not a regular file", path)
	}
	if perm := os.FileMode(st.Mode).Perm(); perm&0o077 != 0 {
		return fmt.Errorf("wake file %s can be read by other users (mode %o); it must be 0600", path, perm)
	}
	if int(st.Uid) != os.Getuid() {
		return fmt.Errorf("wake file %s belongs to another user", path)
	}
	return syscall.SetNonblock(fd, false)
}
