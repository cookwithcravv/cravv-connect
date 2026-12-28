package pathguard

import (
	"errors"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// RealPath returns the path Windows itself reports for the file or folder p
// leads to: symlinks and junctions resolved, 8.3 short names expanded, every
// name spelled as it is on disk, starting with a drive letter. Anything on
// another machine, on a volume without a drive letter, or named in a way
// Windows treats specially is refused with core.ErrPathRefused.
//
// filepath.EvalSymlinks cannot be used: it follows only what os.Lstat
// reports as fs.ModeSymlink (walkSymlinks in Go 1.26's
// path/filepath/symlink.go), and since Go 1.23 a junction is reported as
// fs.ModeIrregular instead (fileStat.mode in os/types_windows.go, only
// IO_REPARSE_TAG_SYMLINK sets ModeSymlink). A junction at the end of the
// path is thus returned unresolved, and one in the middle is an error.
func RealPath(p string) (string, error) {
	if err := refuseSpecial(p); err != nil {
		return "", err
	}
	// Opening a path on a mapped network drive would contact the server. Only
	// that type is refused here: a missing drive is a missing path.
	if len(p) >= 3 && p[1] == ':' && driveType(p[:2]+`\`) == windows.DRIVE_REMOTE {
		return "", refuse("%s is on a network drive", p)
	}
	// No access rights are needed to ask for the name. FILE_FLAG_BACKUP_SEMANTICS
	// is what lets CreateFile open a folder.
	h, err := openHandle(p, 0, windows.FILE_FLAG_BACKUP_SEMANTICS)
	if err != nil {
		return "", &os.PathError{Op: "open", Path: p, Err: err}
	}
	defer windows.CloseHandle(h)
	if t, err := windows.GetFileType(h); err != nil || t != windows.FILE_TYPE_DISK {
		return "", refuse("%s is not on a disk", p)
	}
	return finalPath(h)
}

// refuseSpecial refuses a path that Windows would not take literally.
func refuseSpecial(p string) error {
	if why := windowsPathProblem(p); why != "" {
		return refuse("%q %s", p, why)
	}
	return nil
}

// inspect describes the resolved path and reports whether it is a regular
// file. It uses one handle for all of it: os.Stat would look up the file's
// identity only when os.SameFile asks for it, after a swap that Open is
// there to notice (fileStat.loadFileId in os/types_windows.go).
func inspect(real string) (fi os.FileInfo, regular bool, err error) {
	h, err := openHandle(real, 0, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if err != nil {
		return nil, false, err
	}
	f := os.NewFile(uintptr(h), real)
	defer f.Close()
	d, err := describe(h, real)
	if err != nil {
		return nil, false, err
	}
	if fi, err = f.Stat(); err != nil {
		return nil, false, err
	}
	return fi, d.regular, nil
}

// description is what the checks need to know about an open handle.
type description struct {
	regular bool // a file, not a folder and not a link to another name
	links   uint32
}

// describe reads the facts from the handle, so they hold for the file that
// is open whatever happens to its path. It fails unless the handle is a disk
// file whose real path is still real: a link or junction put into the path
// since it was resolved changes that.
func describe(h windows.Handle, real string) (description, error) {
	if t, err := windows.GetFileType(h); err != nil || t != windows.FILE_TYPE_DISK {
		return description{}, errors.New("not a disk file")
	}
	if now, err := finalPath(h); err != nil || now != real {
		return description{}, errors.New("the path now leads elsewhere")
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return description{}, err
	}
	d := description{
		regular: info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0,
		links:   info.NumberOfLinks,
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		var tag struct{ attributes, reparseTag uint32 } // FILE_ATTRIBUTE_TAG_INFO
		if err := windows.GetFileInformationByHandleEx(h, windows.FileAttributeTagInfo,
			(*byte)(unsafe.Pointer(&tag)), uint32(unsafe.Sizeof(tag))); err != nil {
			return description{}, err
		}
		if isNameSurrogate(tag.reparseTag) {
			d.regular = false
		}
	}
	return d, nil
}

// isNameSurrogate is the IsReparseTagNameSurrogate macro: the tag marks a
// name that stands for another one (symlink, junction). Files kept by
// OneDrive or data deduplication have a tag too, but are the file itself.
func isNameSurrogate(tag uint32) bool { return tag&0x20000000 != 0 }

// openHandle opens an existing file without keeping others from using it.
func openHandle(p string, access, flags uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return windows.InvalidHandle, err
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	return windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, flags, 0)
}

// driveType is GetDriveType for a root such as C:\. Tests replace it.
var driveType = func(root string) uint32 {
	name, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return windows.DRIVE_UNKNOWN
	}
	return windows.GetDriveType(name)
}

// finalPath returns the normalized drive-letter path of an open file.
func finalPath(h windows.Handle) (string, error) {
	buf := make([]uint16, windows.MAX_PATH)
	for {
		// Flags 0: FILE_NAME_NORMALIZED | VOLUME_NAME_DOS.
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", refuse("Windows gives no drive-letter path: %v", err)
		}
		if int(n) < len(buf) {
			return dosPath(windows.UTF16ToString(buf[:n]))
		}
		buf = make([]uint16, n+1)
	}
}

// dosPath turns \\?\X:\folder\file into X:\folder\file and refuses every
// other form, \\?\UNC\server\share above all: a mapped network drive ends up
// there. The rules for special names are applied again, because without the
// \\?\ prefix such a name would mean something else.
func dosPath(final string) (string, error) {
	p, ok := strings.CutPrefix(final, `\\?\`)
	if !ok || len(p) < 3 || p[1] != ':' {
		return "", refuse("%s is not on a local drive", final)
	}
	if err := refuseSpecial(p); err != nil {
		return "", err
	}
	// Some network file systems do report a drive letter.
	switch driveType(p[:3]) {
	case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_CDROM, windows.DRIVE_RAMDISK:
		return p, nil
	}
	return "", refuse("%s is not on a local drive", p)
}
