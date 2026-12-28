//go:build !windows

package pathguard

import (
	"os"
	"path/filepath"
)

// RealPath returns p with every symlink resolved.
func RealPath(p string) (string, error) { return filepath.EvalSymlinks(p) }

// refuseSpecial has nothing to refuse: only Windows gives some names a
// special meaning.
func refuseSpecial(string) error { return nil }

// inspect stats the resolved path and reports whether it is a regular file.
func inspect(real string) (fi os.FileInfo, regular bool, err error) {
	fi, err = os.Stat(real)
	if err != nil {
		return nil, false, err
	}
	return fi, fi.Mode().IsRegular(), nil
}
