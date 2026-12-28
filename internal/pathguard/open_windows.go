package pathguard

import (
	"os"

	"golang.org/x/sys/windows"

	"github.com/cookwithcravv/cravv-connect/internal/core"
)

// afterCheckHook, when set by tests, runs between Check and the open so a
// test can swap the file in that window.
var afterCheckHook func(real string)

// Open runs Check and then opens the file twice: without following a final
// symlink or junction (FILE_FLAG_OPEN_REPARSE_POINT) to check it, and then
// normally to read it. Each handle must still have the path Check resolved
// and be the very file it approved, a regular disk file with a single link
// (a hard link could expose a file stored outside the roots) and no larger
// than core.MaxFileBytes. The returned FileInfo comes from the open handle;
// callers must read at most info.Size() bytes. The caller owns the file and
// must close it. Every refusal wraps core.ErrPathRefused.
func (o *Outbound) Open(projectDir, path string) (*os.File, os.FileInfo, error) {
	real, checked, err := o.Check(projectDir, path)
	if err != nil {
		return nil, nil, err
	}
	if afterCheckHook != nil {
		afterCheckHook(real)
	}
	f, _, err := openChecked(path, real, checked, windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if err != nil {
		return nil, nil, err
	}
	f.Close()
	// Never read through that handle: for a OneDrive or deduplicated file the
	// flag may give the raw placeholder instead of the content, and Windows
	// can hide from us that it is such a file. This open would follow a link
	// swapped in just now, but then the handle has another path and
	// openChecked refuses it.
	return openChecked(path, real, checked, 0)
}

// openChecked opens real and applies every check to the handle.
func openChecked(path, real string, checked os.FileInfo, flags uint32) (_ *os.File, _ os.FileInfo, err error) {
	h, err := openHandle(real, windows.GENERIC_READ, flags)
	if err != nil {
		return nil, nil, refuse("%s cannot be opened", path)
	}
	f := os.NewFile(uintptr(h), real)
	defer func() {
		if err != nil {
			f.Close()
		}
	}()
	d, err := describe(h, real)
	if err != nil {
		return nil, nil, refuse("%s changed while it was being opened", path)
	}
	fi, err := f.Stat()
	if err != nil {
		return nil, nil, refuse("%s cannot be read", path)
	}
	switch {
	case !d.regular:
		return nil, nil, refuse("%s is not a regular file", path)
	case !os.SameFile(checked, fi):
		return nil, nil, refuse("%s changed while it was being opened", path)
	case d.links != 1:
		return nil, nil, refuse("%s has more than one hard link", path)
	case fi.Size() > core.MaxFileBytes:
		return nil, nil, refuse("%s is larger than 100 MB", path)
	}
	return f, fi, nil
}
