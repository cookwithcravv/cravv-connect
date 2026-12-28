//go:build unix

package install

import (
	"os"
	"path/filepath"
)

// createTemp creates the file writeFileAtomic renames to path. setAccess gives
// it mode perm and is called once the content is written.
func createTemp(path string, perm os.FileMode) (tmp *os.File, setAccess func() error, err error) {
	tmp, err = os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return nil, nil, err
	}
	return tmp, func() error { return tmp.Chmod(perm) }, nil
}
