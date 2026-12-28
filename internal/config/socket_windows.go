package config

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

// socketPath returns "" when Windows does not say who the user is or where
// home is; nothing can listen on or connect to that.
func socketPath(home string) string {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return ""
	}
	if home, err = filepath.Abs(home); err != nil {
		return ""
	}
	return pipePath(tu.User.Sid.String(), home)
}
