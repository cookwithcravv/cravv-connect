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

// One command line gives the program the same argument in Windows
// PowerShell, PowerShell 7 and Git Bash.
func TestRealShellsAgree(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	prog, ok := WindowsProgram(self)
	if !ok {
		t.Skipf("the test binary's path needs quotes: %s", self)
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
	if len(shells) == 0 {
		t.Fatal("no shell found")
	}
	for name, sh := range shells {
		for _, path := range []string{
			`C:\Users\a\w`, `C:\Users\Jo O'Brien\w`, `C:\Users\RUNNER~1\w`, `C:\Users\José\w`,
			`C:\Users\a&b\w`, `C:\Users\a,b;c(d)#e@f!g%h{i}\w`, "C:\\Users\\O\u2019B\\w",
		} {
			arg, ok := BothWindowsShells(path)
			if !ok {
				t.Fatalf("no form for %q", path)
			}
			cmd := exec.Command(sh[0], append(sh[1:len(sh):len(sh)], prog+" listen --wake-file "+arg)...)
			cmd.Env = append(os.Environ(), echoEnv+"=1")
			out, err := cmd.CombinedOutput()
			want := "\"listen\"\n\"--wake-file\"\n" + strconv.QuoteToASCII(strings.ReplaceAll(path, `\`, "/")) + "\n"
			if got := strings.ReplaceAll(string(out), "\r\n", "\n"); err != nil || got != want {
				t.Errorf("%s, %s: %v, got %q, want %q", name, arg, err, out, want)
			}
		}
	}
}
