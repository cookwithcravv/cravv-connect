//go:build unix

package install

import (
	"os"
	"path/filepath"
	"testing"
)

// A settings file keeps the mode the user gave it, and a new one is private.
func TestClaudeSettingsFileMode(t *testing.T) {
	for name, want := range map[string]os.FileMode{"existing": 0o644, "new": 0o600} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, ".claude", "settings.json")
			if name == "existing" {
				os.MkdirAll(filepath.Dir(path), 0o700)
				if err := os.WriteFile(path, []byte(existingSettings), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			c := &Claude{Home: home, Run: &fakeRunner{}, LookPath: found}
			if err := c.Install(bg, bin); err != nil {
				t.Fatal(err)
			}
			fi, err := os.Stat(path)
			if err != nil || fi.Mode().Perm() != want {
				t.Fatalf("mode %v, %v; want %v", fi, err, want)
			}
		})
	}
}
