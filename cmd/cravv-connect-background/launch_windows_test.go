package main

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/config"
)

// The program as released, started the way Windows does at sign-in: with a
// command line that quotes both paths.
func TestReleasedLauncher(t *testing.T) {
	prog, home := folders(t)
	launcher := filepath.Join(prog, "cravv-connect-background.exe")
	if out, err := exec.Command("go", "build", "-ldflags", "-H=windowsgui", "-o", launcher, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	bin := addFakeConnect(t, prog)
	out := filepath.Join(t.TempDir(), "started")
	t.Setenv(envFake, out)
	t.Setenv(config.EnvHome, "")
	if b, err := exec.Command(launcher, "--home", home).CombinedOutput(); err != nil {
		t.Fatalf("launcher: %v\n%s", err, b)
	}
	checkStarted(t, out, bin, home)
}
