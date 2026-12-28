package pathguard

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/cookwithcravv/cravv-connect/internal/core"
)

// makeFIFO does nothing: Windows has no FIFOs in the file system. The shared
// test then asks for a missing file, which is refused as well.
func makeFIFO(*testing.T, string) {}

func junction(t *testing.T, link, target string) {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, out)
	}
}

// symlink skips the test when this account may not create symlinks (no
// Developer Mode, not elevated).
func symlink(t *testing.T, target, link string) {
	t.Helper()
	err := os.Symlink(target, link)
	if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
		t.Skip("this Windows account may not create symlinks: turn on Developer Mode or run elevated")
	}
	if err != nil {
		t.Fatal(err)
	}
}

// shortName returns p with 8.3 names, and skips the test when the volume
// does not make them.
func shortName(t *testing.T, p string) string {
	t.Helper()
	in, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, 1024)
	n, err := windows.GetShortPathName(in, &buf[0], uint32(len(buf)))
	if err != nil {
		t.Fatal(err)
	}
	s := windows.UTF16ToString(buf[:n])
	if strings.EqualFold(filepath.Base(s), filepath.Base(p)) {
		t.Skip("this volume has no 8.3 names")
	}
	return s
}

func wantRefused(t *testing.T, proj, path string) {
	t.Helper()
	o := NewOutbound(nil)
	if got, _, err := o.Check(proj, path); !errors.Is(err, core.ErrPathRefused) {
		t.Errorf("Check(%q) = %q, %v; want ErrPathRefused", path, got, err)
	}
	f, _, err := o.Open(proj, path)
	if f != nil {
		f.Close()
	}
	if f != nil || !errors.Is(err, core.ErrPathRefused) {
		t.Errorf("Open(%q) = %v, %v; want ErrPathRefused", path, f, err)
	}
}

func wantOpened(t *testing.T, proj, path, wantReal string) {
	t.Helper()
	f, fi, err := NewOutbound(nil).Open(proj, path)
	if err != nil {
		t.Errorf("Open(%q): %v", path, err)
		return
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil || string(b) != "data" || fi.Size() != 4 {
		t.Errorf("Open(%q) read %q (size %d), %v", path, b, fi.Size(), err)
	}
	if f.Name() != wantReal {
		t.Errorf("Open(%q) opened %q, want %q", path, f.Name(), wantReal)
	}
}

func TestWindowsOpenAccepts(t *testing.T) {
	base := realPath(t, t.TempDir())
	proj := filepath.Join(base, "proj")
	a := writeFile(t, proj, "a.txt")
	named := writeFile(t, proj, "My Files/héllo 日本.txt")
	wantOpened(t, proj, "a.txt", a)
	wantOpened(t, proj, strings.ToUpper(a), a)
	wantOpened(t, proj, strings.ToLower(a), a)
	wantOpened(t, strings.ToUpper(proj), a, a)
	wantOpened(t, proj, filepath.ToSlash(a), a)
	wantOpened(t, proj, "My Files/héllo 日本.txt", named)

	// A project folder that is itself reached through a junction, and a
	// junction that stays inside the project.
	junction(t, filepath.Join(base, "work"), proj)
	wantOpened(t, filepath.Join(base, "work"), "a.txt", a)
	junction(t, filepath.Join(proj, "inside"), filepath.Join(proj, "My Files"))
	wantOpened(t, proj, `inside\héllo 日本.txt`, named)
}

func TestWindowsRefusesSpecialPaths(t *testing.T) {
	base := realPath(t, t.TempDir())
	proj := filepath.Join(base, "proj")
	a := writeFile(t, proj, "a.txt")
	sibling := writeFile(t, base, "projother/x")
	writeFile(t, proj, "ID_RSA")
	writeFile(t, proj, "X.PEM")
	writeFile(t, proj, "notes.txt")
	writeFile(t, proj, "notes.txt:hidden")
	for _, p := range []string{
		"notes.txt:hidden", "notes.txt::$DATA",
		filepath.Join(proj, "NUL"), "con.txt", "CONIN$",
		`\\server\share\x`, `\\?\` + a, `\\.\C:`, `\\.\` + a, `//?/` + filepath.ToSlash(a),
		a[2:], a[:2] + "a.txt",
		a + ".", a + " ", "ID_RSA", "id_rsa", "ID_RSA.", "X.PEM", "X.PEM ",
		sibling, `..\projother\x`, ".", proj,
	} {
		wantRefused(t, proj, p)
	}
}

func TestWindowsRefusesJunctionOut(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	writeFile(t, proj, ".git/config")
	secret := writeFile(t, base, "outside/secret.txt")
	junction(t, filepath.Join(proj, "out"), filepath.Dir(secret))
	junction(t, filepath.Join(proj, "git"), filepath.Join(proj, ".git"))
	wantRefused(t, proj, `out\secret.txt`)
	wantRefused(t, proj, "out")
	wantRefused(t, proj, `git\config`)
}

func TestWindowsRefusesShortNamesOfSecrets(t *testing.T) {
	proj := t.TempDir()
	secret := writeFile(t, proj, "credentials-production.json")
	hidden := writeFile(t, proj, ".hiddenfolder/notes.txt")
	for _, p := range []string{shortName(t, secret), filepath.Join(shortName(t, filepath.Dir(hidden)), "notes.txt")} {
		if rel := filepath.Base(p); isSecretName(rel) {
			t.Fatalf("%q is refused by its short name already, so the test proves nothing", rel)
		}
		wantRefused(t, proj, p)
	}
}

func TestWindowsRefusesHardLinks(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	writeFile(t, proj, "a.txt")
	secret := writeFile(t, base, "outside/secret.txt")
	if err := os.Link(secret, filepath.Join(proj, "innocent.txt")); err != nil {
		t.Fatal(err)
	}
	f, _, err := NewOutbound(nil).Open(proj, "innocent.txt")
	if f != nil {
		f.Close()
	}
	if f != nil || !errors.Is(err, core.ErrPathRefused) {
		t.Fatalf("Open(hard link) = %v, %v; want ErrPathRefused", f, err)
	}
}

func TestWindowsOpenDetectsSwapAfterCheck(t *testing.T) {
	cases := map[string]func(t *testing.T, real, outside string){
		"replaced by another file": func(t *testing.T, real, _ string) {
			tmp := real + ".new"
			if err := os.WriteFile(tmp, []byte("data"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(tmp, real); err != nil {
				t.Fatal(err)
			}
		},
		"replaced by a symlink": func(t *testing.T, real, outside string) {
			if err := os.Remove(real); err != nil {
				t.Fatal(err)
			}
			symlink(t, outside, real)
		},
		"replaced by a symlink to the same file": func(t *testing.T, real, _ string) {
			if err := os.Rename(real, real+".moved"); err != nil {
				t.Fatal(err)
			}
			symlink(t, real+".moved", real)
		},
		"folder replaced by a junction": func(t *testing.T, real, outside string) {
			dir := filepath.Dir(real)
			if err := os.Rename(dir, dir+"-moved"); err != nil {
				t.Fatal(err)
			}
			junction(t, dir, filepath.Dir(outside))
		},
	}
	for name, swap := range cases {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			proj := filepath.Join(base, "proj")
			writeFile(t, proj, "sub/a.txt")
			outside := writeFile(t, base, "outside/a.txt")
			afterCheckHook = func(real string) { swap(t, real, outside) }
			t.Cleanup(func() { afterCheckHook = nil })
			f, _, err := NewOutbound(nil).Open(proj, "sub/a.txt")
			if f != nil {
				f.Close()
			}
			if f != nil || !errors.Is(err, core.ErrPathRefused) {
				t.Fatalf("Open after swap = %v, %v; want ErrPathRefused", f, err)
			}
		})
	}
}

// Open's own size check: Check sees a small file, which then grows.
func TestWindowsOpenRefusesFileGrownPastLimit(t *testing.T) {
	proj := t.TempDir()
	writeFile(t, proj, "a.bin")
	grown := false
	afterCheckHook = func(real string) {
		if err := os.Truncate(real, core.MaxFileBytes+1); err != nil {
			t.Fatal(err)
		}
		grown = true
	}
	t.Cleanup(func() { afterCheckHook = nil })
	f, _, err := NewOutbound(nil).Open(proj, "a.bin")
	if f != nil {
		f.Close()
	}
	if !grown {
		t.Fatalf("Check refused the small file: %v", err)
	}
	if f != nil || !errors.Is(err, core.ErrPathRefused) || !strings.Contains(err.Error(), "larger than 100 MB") {
		t.Fatalf("Open(grown file) = %v, %v; want the size refusal", f, err)
	}
}

func TestWindowsOpenAcceptsLongPath(t *testing.T) {
	proj := realPath(t, t.TempDir())
	rel := filepath.Join(strings.Repeat("a", 100), strings.Repeat("b", 100), strings.Repeat("c", 100), "file.txt")
	want := writeFile(t, proj, rel)
	if len(want) <= 260 {
		t.Fatalf("path has only %d characters", len(want))
	}
	wantOpened(t, proj, rel, want)
	wantOpened(t, proj, want, want)
}

// The second open in Open follows links, so its checks on the handle must
// notice one. A junction needs no special right to create.
func TestOpenCheckedNoticesFollowedLink(t *testing.T) {
	base := realPath(t, t.TempDir())
	target := writeFile(t, base, "real/a.txt")
	junction(t, filepath.Join(base, "j"), filepath.Dir(target))
	checked, regular, err := inspect(target)
	if err != nil || !regular {
		t.Fatalf("inspect = %v, %v", regular, err)
	}
	f, _, err := openChecked("a.txt", target, checked, 0)
	if err != nil {
		t.Fatalf("the file itself: %v", err)
	}
	f.Close()
	f, _, err = openChecked("a.txt", filepath.Join(base, "j", "a.txt"), checked, 0)
	if f != nil {
		f.Close()
	}
	if f != nil || !errors.Is(err, core.ErrPathRefused) {
		t.Fatalf("through a junction = %v, %v; want ErrPathRefused", f, err)
	}
}

// A mapped network drive is refused by its letter alone: resolving the path
// would contact the server.
func TestRealPathAsksForDriveTypeFirst(t *testing.T) {
	file := writeFile(t, realPath(t, t.TempDir()), "a.txt")
	orig := driveType
	t.Cleanup(func() { driveType = orig })
	var asked []string
	driveType = func(root string) uint32 {
		asked = append(asked, root)
		return windows.DRIVE_REMOTE
	}
	// The path exists, so going on to open it would ask a second time (dosPath).
	for _, p := range []string{file, filepath.ToSlash(file)} {
		asked = nil
		got, err := RealPath(p)
		if !errors.Is(err, core.ErrPathRefused) || len(asked) != 1 || asked[0] != file[:3] {
			t.Errorf("RealPath(%q) = %q, %v, asked about %q; want one question and ErrPathRefused", p, got, err, asked)
		}
	}
}

// A project on a network share or a mapped drive is refused with the reason,
// and no server is contacted.
func TestOutboundNamesANetworkProject(t *testing.T) {
	orig := driveType
	t.Cleanup(func() { driveType = orig })
	driveType = func(string) uint32 { return windows.DRIVE_REMOTE }
	proj := t.TempDir()
	writeFile(t, proj, "a.txt")
	for dir, want := range map[string]string{proj: "is on a network drive", `\\server.invalid\share\proj`: "is a network or device path"} {
		_, _, err := NewOutbound(nil).Check(dir, "a.txt")
		if !errors.Is(err, core.ErrPathRefused) || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "local drive of this PC") {
			t.Errorf("Check in %s = %v, want %q", dir, err, want)
		}
	}
}

func TestRealPathMissingDrive(t *testing.T) {
	for c := 'Z'; c >= 'D'; c-- {
		root := string(c) + `:\`
		if driveType(root) != windows.DRIVE_NO_ROOT_DIR {
			continue
		}
		if got, err := RealPath(root + "x"); !errors.Is(err, os.ErrNotExist) || errors.Is(err, core.ErrPathRefused) {
			t.Errorf("RealPath(%q) = %q, %v; want ErrNotExist", root+"x", got, err)
		}
		return
	}
	t.Skip("every drive letter is in use")
}

// OneDrive placeholders and deduplicated files carry a reparse tag but are
// the file itself; symlinks, junctions and WSL links name another one.
func TestNameSurrogateTags(t *testing.T) {
	for tag, want := range map[uint32]bool{
		windows.IO_REPARSE_TAG_SYMLINK:     true,
		windows.IO_REPARSE_TAG_MOUNT_POINT: true,
		0xA000001D:                         true,  // WSL symlink
		0x9000001A:                         false, // cloud file
		0x9000601A:                         false, // cloud file, OneDrive
		0x80000013:                         false, // deduplicated file
	} {
		if got := isNameSurrogate(tag); got != want {
			t.Errorf("isNameSurrogate(%#x) = %v, want %v", tag, got, want)
		}
	}
}

func TestDOSPath(t *testing.T) {
	if got, err := dosPath(`\\?\C:\proj\a.txt`); err != nil || got != `C:\proj\a.txt` {
		t.Errorf("dosPath = %q, %v", got, err)
	}
	for _, p := range []string{
		`\\?\UNC\server\share\x`, `\\?\Volume{26a21bda-a627-11d7-9931-806e6f6e6963}\x`,
		`\\?\GLOBALROOT\Device\x`, `\\server\share\x`, `C:\proj\a.txt`, `\\?\C:`, ``,
		`\\?\C:\proj\a.txt.`, `\\?\C:\proj\a.txt:hidden`, `\\?\C:\proj\nul`,
	} {
		if got, err := dosPath(p); !errors.Is(err, core.ErrPathRefused) {
			t.Errorf("dosPath(%q) = %q, %v; want ErrPathRefused", p, got, err)
		}
	}
}

func TestRealPathWindows(t *testing.T) {
	base := realPath(t, t.TempDir())
	// Both names are too long for 8.3, so each has a short name of its own.
	target := writeFile(t, base, "a long folder name/A long File.txt")
	dir := filepath.Dir(target)
	junction(t, filepath.Join(base, "j"), dir)
	for in, want := range map[string]string{
		filepath.Join(base, "j"):                    dir,
		filepath.Join(base, "j", "a long file.TXT"): target,
		strings.ToLower(target):                     target,
	} {
		if got, err := RealPath(in); err != nil || got != want {
			t.Errorf("RealPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if got, err := RealPath(filepath.Join(base, "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("RealPath(missing) = %q, %v; want ErrNotExist", got, err)
	}
	if got, err := RealPath(`\\server\share`); !errors.Is(err, core.ErrPathRefused) {
		t.Errorf("RealPath(network) = %q, %v; want ErrPathRefused", got, err)
	}
	if got, err := RealPath(shortName(t, target)); err != nil || got != target {
		t.Errorf("RealPath(short name) = %q, %v; want %q", got, err, target)
	}
}
