//go:build unix

package privtest

import (
	"fmt"
	"os"
)

func check(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	want := os.FileMode(0o600)
	if fi.IsDir() {
		want = 0o700
	}
	if got := fi.Mode().Perm(); got != want {
		return fmt.Errorf("mode %o, want %o", got, want)
	}
	return nil
}
