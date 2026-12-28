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

// A file moved in from another folder keeps the access it had there. A
// replacement must not open it to everyone the new folder lets in. Windows
// reports such a file as closed to inheritance (seen on Server 2025), and then
// the replacement gets the same list; if a Windows version reports it as
// inheriting, the replacement is refused.
func TestWriteFileAtomicRefusesWiderFolderAccess(t *testing.T) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(outside, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + tu.User.Sid.String() + ")(A;OICI;FR;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "settings.json")
	if err := os.Rename(outside, path); err != nil {
		t.Fatal(err)
	}
	before := accessList(t, path)
	t.Logf("the moved file is %s", before)
	if strings.Contains(before, ";WD)") {
		t.Fatalf("the moved file has %s", before)
	}
	want := "new"
	err = writeFileAtomic(path, []byte("new"), 0o600)
	if strings.HasPrefix(before, "inheriting") {
		want = "old"
		if err == nil || !strings.Contains(err.Error(), "keep who may use") {
			t.Fatalf("err = %v", err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != want {
		t.Errorf("content %q, %v", b, err)
	}
	if after := accessList(t, path); after != before {
		t.Errorf("access list\n%s, want\n%s", after, before)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("left behind: %v", entries)
	}
}

// The check behind the refusal: a list that also inherits, in a folder that
// lets everyone read.
func TestCopyAccessRefusesWiderFolderAccess(t *testing.T) {
	list := func(sddl string) *windows.ACL {
		sd, err := windows.SecurityDescriptorFromString(sddl)
		if err != nil {
			t.Fatal(err)
		}
		dacl, _, err := sd.DACL()
		if err != nil {
			t.Fatal(err)
		}
		return dacl
	}
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	user := tu.User.Sid.String()
	dir := t.TempDir()
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil,
		list("D:P(A;OICI;FA;;;"+user+")(A;OICI;FR;;;WD)"), nil); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, "tmp")
	if err := os.WriteFile(tmp, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	target := list("D:(A;;FA;;;" + user + ")")
	if err := copyAccess(tmp, target, true); err == nil {
		t.Fatalf("accepted %s", accessList(t, tmp))
	}
	if err := copyAccess(tmp, target, false); err != nil {
		t.Fatalf("without inheritance: %v", err)
	}
}

func TestAllowsMore(t *testing.T) {
	list := func(sddl string) *windows.ACL {
		sd, err := windows.SecurityDescriptorFromString(sddl)
		if err != nil {
			t.Fatal(err)
		}
		dacl, _, err := sd.DACL()
		if err != nil {
			t.Fatal(err)
		}
		return dacl
	}
	const target = "D:(A;;FR;;;WD)(A;;FA;;;SY)"
	for _, c := range []struct {
		name string
		got  *windows.ACL
		want bool
	}{
		{"same", list(target), false},
		{"other order, marked inherited", list("D:(A;ID;FA;;;SY)(A;ID;FR;;;WD)"), false},
		{"less", list("D:(A;;FR;;;SY)"), false},
		{"another group", list("D:(A;;FA;;;SY)(A;;FR;;;BU)"), true},
		{"more rights", list("D:(A;;FA;;;WD)"), true},
		{"a denial", list("D:(D;;FA;;;BU)(A;;FA;;;SY)"), false},
		{"no list at all", nil, true},
	} {
		if got, err := allowsMore(c.got, list(target)); err != nil || got != c.want {
			t.Errorf("%s: %v, %v, want %v", c.name, got, err, c.want)
		}
	}
	if more, err := allowsMore(nil, nil); err != nil || more {
		t.Errorf("both without a list: %v, %v", more, err)
	}
}
