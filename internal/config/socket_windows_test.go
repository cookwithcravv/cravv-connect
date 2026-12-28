package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// However the state folder is spelled, it has one pipe: two daemons on one
// store must meet.
func TestSocketPathOneHomeManySpellings(t *testing.T) {
	home := filepath.Join(t.TempDir(), "a long state folder")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	want := SocketPath(home)
	link := filepath.Join(t.TempDir(), "junction")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, home).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	spellings := map[string]string{
		"junction": link, "letter case": strings.ToUpper(home), "dots": home + `\..\` + filepath.Base(home), "trailing slash": home + `\`,
	}
	if short := shortName(t, home); strings.EqualFold(short, home) {
		t.Log("this volume makes no 8.3 names: not tested")
	} else {
		spellings["8.3 name"] = short
	}
	for name, p := range spellings {
		if got := SocketPath(p); got != want {
			t.Errorf("%s: %s and %s have different pipes", name, p, home)
		}
	}
	// A folder that is not there yet gets the pipe it will have.
	later := filepath.Join(link, "sub", "home")
	before := SocketPath(later)
	if err := os.MkdirAll(later, 0o700); err != nil {
		t.Fatal(err)
	}
	if after := SocketPath(filepath.Join(home, "sub", "home")); after != before {
		t.Errorf("the pipe changed when the folder was made: %s, %s", before, after)
	}
}

func shortName(t *testing.T, p string) string {
	t.Helper()
	in, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	if _, err := windows.GetShortPathName(in, &buf[0], uint32(len(buf))); err != nil {
		t.Fatal(err)
	}
	return windows.UTF16ToString(buf)
}
