package privfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// errNotPrivate is what is left when tightening did not work, for example on
// a disk without access lists (FAT, exFAT). The file is then not used.
var errNotPrivate = errors.New("other users can open it and its access list cannot be changed; " +
	"the cravv-connect folder must be on an NTFS disk and belong to you")

// identity is who may use private files: the current user and SYSTEM.
type identity struct {
	user, system *windows.SID
	// sd has the user as owner and full access for the two, inherited by
	// files and folders below, with nothing inherited from above.
	sd *windows.SECURITY_DESCRIPTOR
}

var self = sync.OnceValues(func() (*identity, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("current user: %w", err)
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, fmt.Errorf("SYSTEM account: %w", err)
	}
	// The owner is named because files made from an admin terminal would
	// otherwise belong to the Administrators group.
	sid := tu.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")(A;OICI;FA;;;SY)")
	if err != nil {
		return nil, fmt.Errorf("access list: %w", err)
	}
	return &identity{user: tu.User.Sid, system: system, sd: sd}, nil
})

func (id *identity) attributes() *windows.SecurityAttributes {
	sa := &windows.SecurityAttributes{SecurityDescriptor: id.sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	return sa
}

// MkdirAll creates dir and missing parents private, and tightens dir if it
// exists.
func MkdirAll(dir string) error {
	id, err := self()
	if err != nil {
		return err
	}
	if err := mkdirAll(id, filepath.Clean(dir)); err != nil {
		return err
	}
	return Protect(dir)
}

// EnsureDir is MkdirAll here: an existing folder is tightened too (see the
// package comment).
func EnsureDir(dir string) error { return MkdirAll(dir) }

func mkdirAll(id *identity, dir string) error {
	if fi, err := os.Stat(dir); err == nil {
		if fi.IsDir() {
			return nil
		}
		return &os.PathError{Op: "mkdir", Path: dir, Err: windows.ERROR_DIRECTORY}
	}
	if parent := filepath.Dir(dir); parent != dir {
		if err := mkdirAll(id, parent); err != nil {
			return err
		}
	}
	if err := mkdir(id, dir); err != nil {
		// Another process may have made it first.
		if fi, serr := os.Stat(dir); serr == nil && fi.IsDir() {
			return nil
		}
		return err
	}
	return nil
}

// Mkdir creates dir private. It is an error if dir exists.
func Mkdir(dir string) error {
	id, err := self()
	if err != nil {
		return err
	}
	return mkdir(id, dir)
}

func mkdir(id *identity, dir string) error {
	p, err := windows.UTF16PtrFromString(dir)
	if err == nil {
		err = windows.CreateDirectory(p, id.attributes())
	}
	if err != nil {
		return &os.PathError{Op: "mkdir", Path: dir, Err: err}
	}
	return nil
}

// OpenFile is os.OpenFile for a private file. A new file has the private
// access list from the start; an existing one that others can open is
// tightened, or not opened at all if that fails.
func OpenFile(path string, flag int) (*os.File, error) {
	id, err := self()
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*os.File, error) {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fail(err)
	}
	access, disposition := openMode(flag)
	attrs := uint32(windows.FILE_ATTRIBUTE_NORMAL)
	if disposition == windows.CREATE_NEW {
		attrs |= windows.FILE_FLAG_OPEN_REPARSE_POINT // a link counts as existing
	}
	h, err := windows.CreateFile(name, access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		id.attributes(), disposition, attrs, 0)
	if err != nil {
		return fail(err)
	}
	f := os.NewFile(uintptr(h), path)
	if err := protectOpen(id, h, path); err != nil {
		f.Close()
		return fail(err)
	}
	// Truncated only now, so a file that is refused keeps its content.
	if flag&os.O_TRUNC != 0 {
		if err := f.Truncate(0); err != nil {
			f.Close()
			return nil, err
		}
	}
	return f, nil
}

// openMode turns os.OpenFile flags (O_TRUNC excepted) into CreateFile's.
func openMode(flag int) (access, disposition uint32) {
	switch flag & (os.O_RDONLY | os.O_WRONLY | os.O_RDWR) {
	case os.O_WRONLY:
		access = windows.GENERIC_WRITE
	case os.O_RDWR:
		access = windows.GENERIC_READ | windows.GENERIC_WRITE
	default:
		access = windows.GENERIC_READ
	}
	if flag&os.O_APPEND != 0 {
		// Without the right to write elsewhere, every write goes to the end.
		access &^= windows.GENERIC_WRITE
		access |= windows.FILE_APPEND_DATA | windows.FILE_WRITE_ATTRIBUTES | windows.READ_CONTROL | windows.SYNCHRONIZE
	}
	switch {
	case flag&(os.O_CREATE|os.O_EXCL) == os.O_CREATE|os.O_EXCL:
		disposition = windows.CREATE_NEW
	case flag&os.O_CREATE != 0:
		disposition = windows.OPEN_ALWAYS
	default:
		disposition = windows.OPEN_EXISTING
	}
	return access, disposition
}

// Protect tightens an existing file or folder. Files and folders below that
// only have what they inherited follow.
func Protect(path string) error {
	id, err := self()
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return &os.PathError{Op: "protect", Path: path, Err: err}
	}
	// Backup semantics is what lets a folder be opened.
	h, err := windows.CreateFile(name, windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return &os.PathError{Op: "protect", Path: path, Err: err}
	}
	defer windows.CloseHandle(h)
	if err := protectOpen(id, h, path); err != nil {
		return &os.PathError{Op: "protect", Path: path, Err: err}
	}
	return nil
}

// ProtectOpen tightens a file OpenFile returned.
func ProtectOpen(f *os.File) error {
	id, err := self()
	if err != nil {
		return err
	}
	if err := protectOpen(id, windows.Handle(f.Fd()), f.Name()); err != nil {
		return &os.PathError{Op: "protect", Path: f.Name(), Err: err}
	}
	return nil
}

// protectOpen makes the file or folder h, opened at path, private unless it
// already is. The access list is changed by path, which also updates what is
// below a folder, and then checked on h: if path names something else by now,
// h is still open to others and the caller gets an error.
func protectOpen(id *identity, h windows.Handle, path string) error {
	a, err := id.accessTo(h)
	if err != nil {
		return err
	}
	if a.settled() {
		return nil
	}
	dacl, _, err := id.sd.DACL()
	if err != nil {
		return err
	}
	// The access list first: it gives this user the right to take ownership.
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		return fmt.Errorf("%w (%w)", errNotPrivate, err)
	}
	if !a.owned {
		if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
			windows.OWNER_SECURITY_INFORMATION, id.user, nil, nil, nil); err != nil {
			return fmt.Errorf("%w (%w)", errNotPrivate, err)
		}
	}
	if a, err = id.accessTo(h); err != nil {
		return err
	}
	if !a.settled() {
		return errNotPrivate
	}
	return nil
}

// access is who can use an open file or folder.
type access struct {
	owned     bool // the current user is the owner
	closed    bool // only the current user and SYSTEM have access
	protected bool // nothing is inherited from the folder above
	folder    bool
	passesOn  bool // new files and folders below get full access for exactly the two
}

// settled reports whether nothing needs tightening. A folder must also hand its
// access on: other libraries create files in it without an access list.
func (a access) settled() bool {
	return a.owned && a.closed && a.protected && (!a.folder || a.passesOn)
}

// inherited reports whether ace gives full access to the folder it is on and
// to everything below it.
func inherited(ace *windows.ACCESS_ALLOWED_ACE) bool {
	const all = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	const limited = windows.INHERIT_ONLY_ACE | windows.NO_PROPAGATE_INHERIT_ACE
	return ace.Header.AceFlags&(all|limited) == all && ace.Mask&fileAllAccess == fileAllAccess
}

// fileAllAccess is FILE_ALL_ACCESS, which FA in the descriptor stands for.
const fileAllAccess = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1FF

func (id *identity) accessTo(h windows.Handle) (access, error) {
	var a access
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return a, fmt.Errorf("read the file information: %w", err)
	}
	a.folder = info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return a, fmt.Errorf("read the access list: %w", err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return a, fmt.Errorf("read the owner: %w", err)
	}
	a.owned = owner != nil && owner.Equals(id.user)
	control, _, err := sd.Control()
	if err != nil {
		return a, fmt.Errorf("read the access list: %w", err)
	}
	a.protected = control&windows.SE_DACL_PROTECTED != 0
	dacl, _, err := sd.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || err == nil && dacl == nil {
		return a, nil // no access list: everyone has full access
	}
	if err != nil {
		return a, fmt.Errorf("read the access list: %w", err)
	}
	var user, system, denied bool
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return a, fmt.Errorf("read the access list: %w", err)
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			denied = true // takes access away
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			// Both are the same for a process running as SYSTEM.
			isUser, isSystem := sid.Equals(id.user), sid.Equals(id.system)
			user = user || isUser && inherited(ace)
			system = system || isSystem && inherited(ace)
			if isUser || isSystem {
				continue
			}
		}
		return a, nil // someone else, or a kind of entry we cannot judge
	}
	a.closed = true
	a.passesOn = user && system && !denied
	return a, nil
}

// OpenOwned opens the wake file at path only if it is a regular file (not a
// link) owned by this user and closed to everyone but the user and SYSTEM. The
// checks run on the opened handle, so the path cannot be swapped between a
// check and the open: a link is opened itself, not followed.
func OpenOwned(path string) (*os.File, error) {
	id, err := self()
	if err != nil {
		return nil, fmt.Errorf("wake file: %w", err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, fmt.Errorf("wake file: %w", &os.PathError{Op: "open", Path: path, Err: err})
	}
	// Backup semantics opens a folder too, so it gets its own message.
	h, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, fmt.Errorf("wake file: %w", &os.PathError{Op: "open", Path: path, Err: err})
	}
	if err := id.checkOwned(h, path); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func (id *identity) checkOwned(h windows.Handle, path string) error {
	// A pipe or a device has no file information to check.
	if t, err := windows.GetFileType(h); err != nil || t != windows.FILE_TYPE_DISK {
		return fmt.Errorf("wake file %s is not a regular file", path)
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return fmt.Errorf("wake file: %w", err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("wake file %s is a symbolic link", path)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return fmt.Errorf("wake file %s is not a regular file", path)
	}
	a, err := id.accessTo(h)
	if err != nil {
		return fmt.Errorf("wake file: %w", err)
	}
	if !a.closed {
		return fmt.Errorf("wake file %s can be read by other users; only you and SYSTEM may have access", path)
	}
	if !a.owned {
		return fmt.Errorf("wake file %s belongs to another user", path)
	}
	return nil
}
