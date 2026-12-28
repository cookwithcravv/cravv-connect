package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The temporary folder can be a junction to another drive, and the program can
// be started by either path. filepath.EvalSymlinks does not follow junctions.
func TestTemporaryBinaryThroughAJunction(t *testing.T) {
	base := t.TempDir()
	real, link, other := filepath.Join(base, "real"), filepath.Join(base, "link"), filepath.Join(base, "other")
	for _, dir := range []string{real, other} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "cravv-connect.exe"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, real).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, out)
	}
	for _, tc := range []struct {
		tmp, bin string
		want     bool
	}{
		{link, real, true},
		{real, link, true},
		{link, link, true},
		{link, other, false},
	} {
		t.Setenv("TMP", tc.tmp) // what os.TempDir reads first
		if got := isTemporaryBinary("windows", filepath.Join(tc.bin, "cravv-connect.exe")); got != tc.want {
			t.Errorf("TMP=%s, %s: %v", tc.tmp, tc.bin, got)
		}
	}
}
