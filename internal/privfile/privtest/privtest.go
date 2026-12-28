// Package privtest checks in tests that a file or folder is closed to other
// users. It looks at the disk itself instead of asking privfile.
package privtest

import "testing"

// Private fails the test unless only the current user (on Windows also
// SYSTEM) can use path: on Unix a mode of 0600 for a file and 0700 for a
// folder, on Windows the access list.
func Private(t testing.TB, path string) {
	t.Helper()
	if err := check(path); err != nil {
		t.Fatalf("%s is not private: %v", path, err)
	}
}
