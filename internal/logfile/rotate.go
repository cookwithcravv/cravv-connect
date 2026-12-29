// Package logfile is a small size-based rotating log file for the daemon.
package logfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"sync"

	"github.com/cookwithcravv/cravv-connect/internal/privfile"
)

// Daemon log defaults: rotate at 10 MiB and keep 3 old files, so the log
// never takes more than about 40 MiB.
const (
	DefaultMaxBytes = 10 << 20
	DefaultKeep     = 3
)

// Rotating is an io.WriteCloser that appends to path and, when a write would
// take the file past maxBytes, renames path to path.1 (path.1 to path.2, and
// so on, dropping anything past path.<keep>) and starts a new file. A single
// write is never split. It is safe for concurrent use.
type Rotating struct {
	mu   sync.Mutex
	path string
	max  int64
	keep int
	f    *os.File
	size int64

	// appendOnFail keeps writing to the current file when it cannot be
	// renamed, and tries again after some more growth. Windows needs it: a
	// file another program has open there cannot be renamed, so without it
	// anyone following the log would end the daemon's logging for good.
	appendOnFail bool
	closed       bool  // by Close, so not to be opened again
	retryAt      int64 // the size to pass before a failed rotation is tried again (0: none failed)
	free         int   // the empty path.<free> a failed rotation left (0: none)

	// Tests replace these.
	rename   func(from, to string) error
	openFile func(path string, flag int) (*os.File, error)
}

// Open opens (or creates private) path for appending. maxBytes <= 0 and
// keep < 1 use the defaults.
func Open(path string, maxBytes int64, keep int) (*Rotating, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	if keep < 1 {
		keep = DefaultKeep
	}
	r := &Rotating{path: path, max: maxBytes, keep: keep,
		appendOnFail: runtime.GOOS == "windows", rename: os.Rename, openFile: privfile.OpenFile}
	if err := r.open(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Rotating) open() error {
	f, err := r.openFile(r.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY)
	if err != nil {
		return err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	r.f, r.size = f, fi.Size()
	return nil
}

// Write appends p, rotating first when p would not fit.
func (r *Rotating) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		if r.closed || !r.appendOnFail {
			return 0, fs.ErrClosed
		}
		if err := r.open(); err != nil {
			return 0, err
		}
	}
	if next := r.size + int64(len(p)); r.size > 0 && next > r.max && next > r.retryAt {
		if err := r.rotate(); err != nil {
			if !r.appendOnFail {
				return 0, err
			}
			if err := r.open(); err != nil {
				return 0, err // the next write tries to open it again
			}
		}
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	return n, err
}

// rotate shifts path.i to path.i+1, path to path.1, and opens a new path. When
// a rename fails, the next call continues with that rename: starting over would
// drop another old file each time.
func (r *Rotating) rotate() error {
	if err := r.f.Close(); err != nil {
		return err
	}
	r.f = nil
	r.retryAt = r.size + r.max/10
	if r.free == 0 {
		if err := os.Remove(r.old(r.keep)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		r.free = r.keep
	}
	for ; r.free >= 1; r.free-- {
		if err := r.rename(r.old(r.free-1), r.old(r.free)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	r.retryAt = 0
	return r.open()
}

// old names old file i; 0 is the current file.
func (r *Rotating) old(i int) string {
	if i == 0 {
		return r.path
	}
	return fmt.Sprintf("%s.%d", r.path, i)
}

// Close closes the current file.
func (r *Rotating) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}
