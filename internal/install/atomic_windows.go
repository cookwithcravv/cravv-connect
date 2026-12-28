package install

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"github.com/cookwithcravv/cravv-connect/internal/privfile"
)

// createTemp creates the file writeFileAtomic renames to path. A mode is only
// the read-only flag here, so it is not used: a new file has the access its
// folder hands down, and one that replaces path gets path's access list.
//
// Until setAccess is called, which is once the content is written, a
// replacement is open to the current user and SYSTEM only. So the content is
// never open to anyone who could not read path.
func createTemp(path string, _ os.FileMode) (tmp *os.File, setAccess func() error, err error) {
	dir, prefix := filepath.Dir(path), "."+filepath.Base(path)+".tmp"
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if errors.Is(err, fs.ErrNotExist) {
		tmp, err = os.CreateTemp(dir, prefix+"*")
		return tmp, func() error { return nil }, err
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read who may use %s: %w", path, err)
	}
	control, _, err := sd.Control()
	if err != nil {
		return nil, nil, fmt.Errorf("read who may use %s: %w", path, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return nil, nil, fmt.Errorf("read who may use %s: %w", path, err)
	}
	info := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
	if control&windows.SE_DACL_PROTECTED != 0 {
		info |= windows.PROTECTED_DACL_SECURITY_INFORMATION
	} else {
		// What path inherits, the replacement inherits from the same folder.
		info |= windows.UNPROTECTED_DACL_SECURITY_INFORMATION
	}
	tmp, err = privfile.OpenFile(filepath.Join(dir, prefix+rand.Text()), os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return nil, nil, err
	}
	return tmp, func() error {
		if err := windows.SetNamedSecurityInfo(tmp.Name(), windows.SE_FILE_OBJECT, info, nil, nil, dacl, nil); err != nil {
			return fmt.Errorf("keep who may use %s: %w", path, err)
		}
		return nil
	}, nil
}
