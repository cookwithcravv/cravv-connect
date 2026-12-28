package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// accessList is path's access list in text form, without the flags that only
// record how it was made.
func accessList(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	_, entries, _ := strings.Cut(sd.String(), "(")
	if control&windows.SE_DACL_PROTECTED != 0 {
		return "closed (" + entries
	}
	return "inheriting (" + entries
}

// Replacing a settings file keeps who may use it, whether the person
// restricted it, opened it, or left it as the folder has it.
func TestWriteFileAtomicKeepsAccessList(t *testing.T) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	user := tu.User.Sid.String()
	for name, c := range map[string]struct {
		sddl string
		info windows.SECURITY_INFORMATION
	}{
		"restricted":       {"D:P(A;;FA;;;" + user + ")", windows.PROTECTED_DACL_SECURITY_INFORMATION},
		"shared":           {"D:P(A;;FA;;;" + user + ")(A;;FR;;;WD)", windows.PROTECTED_DACL_SECURITY_INFORMATION},
		"as the folder is": {},
		"folder and more":  {"D:(A;;FR;;;WD)", windows.UNPROTECTED_DACL_SECURITY_INFORMATION},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
			if c.sddl != "" {
				sd, err := windows.SecurityDescriptorFromString(c.sddl)
				if err != nil {
					t.Fatal(err)
				}
				dacl, _, err := sd.DACL()
				if err != nil {
					t.Fatal(err)
				}
				if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
					windows.DACL_SECURITY_INFORMATION|c.info, nil, nil, dacl, nil); err != nil {
					t.Fatal(err)
				}
			}
			before := accessList(t, path)
			if err := writeFileAtomic(path, []byte("new"), 0o600); err != nil {
				t.Fatal(err)
			}
			if after := accessList(t, path); after != before {
				t.Errorf("access list\n%s, want\n%s", after, before)
			}
			if b, err := os.ReadFile(path); err != nil || string(b) != "new" {
				t.Errorf("content %q, %v", b, err)
			}
			if entries, _ := os.ReadDir(dir); len(entries) != 1 {
				t.Errorf("left behind: %v", entries)
			}
		})
	}
}

func TestWriteFileAtomicNewFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "settings.json")
	if err := writeFileAtomic(path, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if a := accessList(t, path); !strings.HasPrefix(a, "inheriting") {
		t.Errorf("a new file does not follow its folder: %s", a)
	}
}
