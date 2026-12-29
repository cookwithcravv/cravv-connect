package shellarg

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const echoEnv = "SHELLARG_TEST_ECHO"

// TestMain lets the shells below start this test binary to print the
// arguments it got, in ASCII so no console encoding changes them.
func TestMain(m *testing.M) {
	if os.Getenv(echoEnv) != "" {
		for _, a := range os.Args[1:] {
			fmt.Println(strconv.QuoteToASCII(a))
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// plainCopy copies the test binary to the folder all users share, whose
// path needs no quotes, and returns the program to put on a command line.
func plainCopy(t *testing.T, exe string) string {
	t.Helper()
	dir, err := os.MkdirTemp(os.Getenv("PUBLIC"), "shellarg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	to := copyTo(t, exe, dir)
	prog, ok := WindowsProgram(to)
	if !ok {
		t.Fatalf("this path needs quotes too: %s", to)
	}
	return prog
}

func copyTo(t *testing.T, exe, dir string) string {
	t.Helper()
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(dir, "echo.exe")
	if err := os.WriteFile(to, b, 0o700); err != nil {
		t.Fatal(err)
	}
	return to
}

// One command line gives the program the same argument in Windows
// PowerShell, PowerShell 7 and Git Bash.
func TestRealShellsAgree(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	prog, ok := WindowsProgram(self)
	if !ok { // a temporary folder with spaces, say: run a copy from a plain path
		prog = plainCopy(t, self)
	}
	shells := map[string][]string{}
	for _, name := range []string{"powershell", "pwsh"} {
		if p, err := exec.LookPath(name); err == nil {
			shells[name] = []string{p, "-NoProfile", "-NonInteractive", "-Command"}
		}
	}
	// Not bash from PATH: that may be the WSL one.
	bash := filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe")
	if _, err := os.Stat(bash); err == nil {
		shells["git bash"] = []string{bash, "-c"}
	}
	for _, name := range []string{"powershell", "git bash"} {
		if shells[name] != nil {
			continue
		}
		if os.Getenv("CI") != "" {
			t.Fatalf("%s not found: CI must run both", name)
		}
		t.Logf("%s not found, not tested", name)
	}
	// A program in the folder of a user whose name has spaces and quotes.
	odd := filepath.Join(t.TempDir(), "Zo\u00eb O'Neil O\u2019B")
	if err := os.Mkdir(odd, 0o700); err != nil {
		t.Fatal(err)
	}
	oddProg := copyTo(t, self, odd)
	for name, sh := range shells {
		for _, path := range []string{
			`C:\Users\a\w`, `C:\Users\Jo O'Brien\w`, `C:\Users\RUNNER~1\w`, `C:\Users\José\w`,
			`C:\Users\a&b\w`, `C:\Users\a,b;c(d)#e@f!g%h{i}\w`, "C:\\Users\\O\u2019B\\w",
		} {
			arg, ok := BothWindowsShells(path)
			if !ok {
				t.Fatalf("no form for %q", path)
			}
			viaPS, ok := ViaPowerShell(oddProg, "listen", "--wake-file", path)
			if !ok {
				t.Fatalf("no form for %q and %q", oddProg, path)
			}
			for _, line := range []string{prog + " listen --wake-file " + arg, viaPS} {
				cmd := exec.Command(sh[0], append(sh[1:len(sh):len(sh)], line)...)
				cmd.Env = append(os.Environ(), echoEnv+"=1")
				out, err := cmd.CombinedOutput()
				want := "\"listen\"\n\"--wake-file\"\n" + strconv.QuoteToASCII(strings.ReplaceAll(path, `\`, "/")) + "\n"
				if got := strings.ReplaceAll(string(out), "\r\n", "\n"); err != nil || got != want {
					t.Errorf("%s, %s: %v, got %q, want %q", name, line, err, out, want)
				}
			}
		}
	}
}
