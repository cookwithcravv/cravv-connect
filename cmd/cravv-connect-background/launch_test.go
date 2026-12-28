package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/config"
)

// envFake makes this test binary play cravv-connect.exe: it reports how it
// was started in the file named here and exits.
const envFake = "CRAVV_TEST_FAKE_CONNECT"

type started struct {
	Exe, Home, Dir string
	Args           []string
}

func TestMain(m *testing.M) {
	out := os.Getenv(envFake)
	if out == "" {
		os.Exit(m.Run())
	}
	exe, _ := os.Executable()
	dir, _ := os.Getwd()
	b, _ := json.Marshal(started{Exe: exe, Home: os.Getenv(config.EnvHome), Dir: dir, Args: os.Args[1:]})
	os.Stderr.WriteString("early output\n")
	if os.WriteFile(out+".tmp", b, 0o600) != nil || os.Rename(out+".tmp", out) != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// folders makes a program folder and a state folder with spaces and letters
// outside ASCII in their names.
func folders(t *testing.T) (prog, home string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	prog, home = filepath.Join(base, "José Ünal apps"), filepath.Join(base, "日本 state")
	for _, d := range []string{prog, home} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return prog, home
}

// addFakeConnect copies this test binary to dir as cravv-connect.exe.
func addFakeConnect(t *testing.T, dir string) string {
	t.Helper()
	in, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	path := filepath.Join(dir, "cravv-connect.exe")
	out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func checkStarted(t *testing.T, out, bin, home string) {
	t.Helper()
	var b []byte
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var err error
		if b, err = os.ReadFile(out); err == nil {
			break
		}
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(filepath.Join(home, "daemon-stderr.log"))
			t.Fatalf("cravv-connect.exe did not start; stderr log: %s", log)
		}
	}
	var got started
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if !sameFile(t, got.Exe, bin) || got.Home != home || !sameFile(t, got.Dir, home) {
		t.Errorf("started %+v, want %s with home %s", got, bin, home)
	}
	if want := []string{"daemon", "run", "--log-file", filepath.Join(home, "daemon.log")}; !slices.Equal(got.Args, want) {
		t.Errorf("args %q, want %q", got.Args, want)
	}
	log, err := os.ReadFile(filepath.Join(home, "daemon-stderr.log"))
	if err != nil || string(log) != "early output\n" {
		t.Errorf("stderr log %q, %v", log, err)
	}
}

func sameFile(t *testing.T, a, b string) bool {
	t.Helper()
	fa, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	fb, err := os.Stat(b)
	if err != nil {
		t.Fatal(err)
	}
	return os.SameFile(fa, fb)
}

func TestLaunchStartsTheProgramBesideIt(t *testing.T) {
	prog, home := folders(t)
	bin := addFakeConnect(t, prog)
	out := filepath.Join(t.TempDir(), "started")
	t.Setenv(envFake, out)
	t.Setenv(config.EnvHome, "somewhere else")
	if err := launch(filepath.Join(prog, "cravv-connect-background.exe"), []string{"--home", home}); err != nil {
		t.Fatal(err)
	}
	checkStarted(t, out, bin, home)
}

// A cravv-connect.exe in the current folder or on PATH may be anyone's.
func TestLaunchIgnoresOtherPrograms(t *testing.T) {
	prog, home := folders(t)
	other := t.TempDir()
	addFakeConnect(t, other)
	out := filepath.Join(t.TempDir(), "started")
	t.Setenv(envFake, out)
	t.Setenv("PATH", other)
	t.Chdir(other)
	if err := launch(filepath.Join(prog, "cravv-connect-background.exe"), []string{"--home", home}); err == nil {
		t.Error("no error without a cravv-connect.exe beside the launcher")
	}
	// Nobody sees the launcher's own output, so the reason is in the log.
	log, err := os.ReadFile(filepath.Join(home, "daemon-stderr.log"))
	if err != nil || !strings.Contains(string(log), "cravv-connect.exe") {
		t.Errorf("stderr log %q, %v", log, err)
	}
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(out); err == nil {
		t.Error("another cravv-connect.exe was started")
	}
}

func TestLaunchRefusesBadArguments(t *testing.T) {
	for _, args := range [][]string{nil, {"--home", ""}, {"--home", "state"}, {"--home", t.TempDir(), "extra"}, {"--other"}} {
		if err := launch(filepath.Join(t.TempDir(), "cravv-connect-background.exe"), args); err == nil {
			t.Errorf("launch(%q) succeeded", args)
		}
	}
}

// The launcher does not link internal/config, so its names are checked here.
func TestNamesMatchConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	p, err := config.ResolvePaths()
	if err != nil {
		t.Fatal(err)
	}
	if envHome != config.EnvHome || filepath.Join(home, logName) != p.Log || filepath.Join(home, stderrLogName) != p.StderrLog() {
		t.Errorf("launcher uses %s, %s, %s on %s", envHome, logName, stderrLogName, runtime.GOOS)
	}
}
