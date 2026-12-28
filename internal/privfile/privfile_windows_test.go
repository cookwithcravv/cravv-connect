package privfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// wantPrivate reads the access list back and fails unless it names only the
// current user and SYSTEM and the owner is the current user.
func wantPrivate(t *testing.T, path string, notInherited bool) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		t.Fatal(err)
	}
	if notInherited {
		if owner, _, err := sd.Owner(); err != nil || !owner.Equals(tu.User.Sid) {
			t.Fatalf("%s: owner %v (%v), want %v", path, owner, err, tu.User.Sid)
		}
		if c, _, err := sd.Control(); err != nil || c&windows.SE_DACL_PROTECTED == 0 {
			t.Fatalf("%s inherits access: %s", path, sd)
		}
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("%s: no access list (%v)", path, err)
	}
	seen := map[string]bool{}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatal(err)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.Equals(tu.User.Sid) && !sid.Equals(system) {
			t.Fatalf("%s: access for %v: %s", path, sid, sd)
		}
		seen[sid.String()] = true
	}
	if len(seen) != 2 {
		t.Fatalf("%s: want exactly the user and SYSTEM: %s", path, sd)
	}
}

// openToEveryone gives path an entry for Everyone, inherited by children.
func openToEveryone(t *testing.T, path string) {
	t.Helper()
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + tu.User.Sid.String() + ")(A;OICI;FR;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

func TestMkdirAllAccessList(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	if err := MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	wantPrivate(t, dir, true)
	wantPrivate(t, filepath.Dir(dir), true)
	if err := MkdirAll(dir); err != nil {
		t.Fatalf("again: %v", err)
	}
	p := filepath.Join(dir, "f")
	if err := WriteFile(p, []byte("x")); err != nil {
		t.Fatal(err)
	}
	wantPrivate(t, p, true)
}

// A file another library creates in a private folder (store.db-wal) is
// private through inheritance.
func TestChildFileIsPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "home")
	if err := MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "child")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantPrivate(t, p, false)
}

func TestOpenOwnedRefusesReadableByOthers(t *testing.T) {
	p := filepath.Join(t.TempDir(), "wake")
	if err := WriteFile(p, []byte("token")); err != nil {
		t.Fatal(err)
	}
	openToEveryone(t, p)
	if f, err := OpenOwned(p); err == nil || !strings.Contains(err.Error(), "can be read by other users") {
		t.Fatalf("OpenOwned = %v, %v", f, err)
	}
}

// The folder and what is already in it: other users can reach a file by its
// full path without access to the folder, so the files must close too.
func TestProtectTightensExistingFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "home")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	openToEveryone(t, dir)
	child := filepath.Join(dir, "child")
	if err := os.WriteFile(child, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Protect(dir); err != nil {
		t.Fatal(err)
	}
	wantPrivate(t, dir, true)
	wantPrivate(t, child, false)
}

func TestOpenFileTightensExistingFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	openToEveryone(t, p)
	f, err := OpenFile(p, os.O_WRONLY|os.O_APPEND)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	wantPrivate(t, p, true)
}
