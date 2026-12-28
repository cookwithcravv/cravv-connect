package install

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/cookwithcravv/cravv-connect/internal/privfile"
)

// createTemp creates the file writeFileAtomic renames to path. A mode is only
// the read-only flag here, so it is not used: a new file has the access its
// folder hands down, and one that replaces path has path's access list before
// anything is written to it. If that would let in anyone path does not, it is
// an error and path stays as it is. setAccess has nothing left to do.
func createTemp(path string, _ os.FileMode) (tmp *os.File, setAccess func() error, err error) {
	setAccess = func() error { return nil }
	dir, prefix := filepath.Dir(path), "."+filepath.Base(path)+".tmp"
	target, inherits, err := readAccess(path)
	if errors.Is(err, fs.ErrNotExist) {
		tmp, err = os.CreateTemp(dir, prefix+"*")
		return tmp, setAccess, err
	}
	if err != nil {
		return nil, nil, err
	}
	tmp, err = privfile.OpenFile(filepath.Join(dir, prefix+rand.Text()), os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return nil, nil, err
	}
	if err := copyAccess(tmp.Name(), target, inherits); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, nil, fmt.Errorf("keep who may use %s: %w", path, err)
	}
	return tmp, setAccess, nil
}

// readAccess returns path's access list (nil: everyone has full access) and
// whether it also inherits from its folder.
func readAccess(path string) (dacl *windows.ACL, inherits bool, err error) {
	fail := func(err error) (*windows.ACL, bool, error) {
		return nil, false, fmt.Errorf("read who may use %s: %w", path, err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fail(err)
	}
	if sd == nil {
		return fail(errors.New("Windows returned nothing"))
	}
	control, _, err := sd.Control()
	if err != nil {
		return fail(err)
	}
	if dacl, _, err = sd.DACL(); err != nil {
		return fail(err)
	}
	return dacl, control&windows.SE_DACL_PROTECTED == 0, nil
}

// copyAccess gives the file tmp the access list target. With inherits, Windows
// takes the inherited part from the folder as it is now. That can be more than
// target has, for example when the file was moved here, so it is checked.
func copyAccess(tmp string, target *windows.ACL, inherits bool) error {
	info := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	if inherits {
		info = windows.DACL_SECURITY_INFORMATION | windows.UNPROTECTED_DACL_SECURITY_INFORMATION
	}
	if err := windows.SetNamedSecurityInfo(tmp, windows.SE_FILE_OBJECT, info, nil, nil, target, nil); err != nil {
		return err
	}
	got, _, err := readAccess(tmp)
	if err != nil {
		return err
	}
	more, err := allowsMore(got, target)
	if err != nil {
		return err
	}
	if more {
		return errors.New("its folder now gives access to others that the file itself does not; check the file's permissions")
	}
	return nil
}

// allowsMore reports whether got allows a user or group anything that target
// does not.
func allowsMore(got, target *windows.ACL) (bool, error) {
	if target == nil {
		return false, nil // everyone already has full access
	}
	if got == nil {
		return true, nil
	}
	has, err := allowed(target)
	if err != nil {
		return false, err
	}
	gets, err := allowed(got)
	if err != nil {
		return false, err
	}
	for sid, mask := range gets {
		if mask&^has[sid] != 0 {
			return true, nil
		}
	}
	return false, nil
}

// allowed returns the rights each user or group is given in dacl.
func allowed(dacl *windows.ACL) (map[string]windows.ACCESS_MASK, error) {
	m := map[string]windows.ACCESS_MASK{}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return nil, err
		}
		switch ace.Header.AceType {
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			m[(*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()] |= ace.Mask
		case windows.ACCESS_DENIED_ACE_TYPE:
		default:
			return nil, errors.New("its access list has a kind of entry that cannot be compared")
		}
	}
	return m, nil
}
