// Package privfile creates and opens the files and folders only the current
// user may use: the state folder and everything in it. On Unix that is mode
// 0600 or 0700. On Windows a mode protects nothing, so files and folders get
// an access list with only the current user and SYSTEM, which is set when they
// are created and does not inherit anything.
//
// Windows lets a user open a file by its full path without access to the
// folders above it, so there every file is closed on its own as well: OpenFile
// and EnsureDir also tighten what already exists. On Unix they leave an
// existing mode alone; MkdirAll, Protect and ProtectOpen tighten it.
package privfile

import "os"

// WriteFile replaces the content of path, creating it private.
func WriteFile(path string, data []byte) error {
	f, err := OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
