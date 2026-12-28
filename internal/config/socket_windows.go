package config

import (
	"path/filepath"
	"strings"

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
	return pipePath(tu.User.Sid.String(), finalPath(home))
}

// finalPath spells dir the way Windows itself does: 8.3 names in full and
// links, junctions and subst drives resolved. Two spellings of one state
// folder must give one pipe, or two daemons could run on it. What does not
// exist yet is kept as it is, below the part that does.
func finalPath(dir string) string {
	if p, ok := finalName(dir); ok {
		return p
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		return dir
	}
	return filepath.Join(finalPath(parent), filepath.Base(dir))
}

func finalName(dir string) (string, bool) {
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return "", false
	}
	// Asking for the name needs no access rights. Backup semantics is what
	// lets a folder be opened.
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil || int(n) >= len(buf) {
		return "", false
	}
	p := windows.UTF16ToString(buf[:n])
	if share, ok := strings.CutPrefix(p, `\\?\UNC\`); ok {
		return `\\` + share, true
	}
	return strings.TrimPrefix(p, `\\?\`), true
}
