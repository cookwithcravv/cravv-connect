package sqlite

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/cookwithcravv/cravv-connect/internal/privfile"
)

// The write-ahead log holds the same data as the database, so opening the
// store closes one that others can read.
func TestOpenTightensWALFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.db")
	first, err := Open(path) // stays open, so its files stay
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if err := first.SetSetting(t.Context(), "k", "v"); err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path + "-wal", path + "-shm"} {
		if err := windows.SetNamedSecurityInfo(p, windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
	}
	second, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	for _, p := range []string{path + "-wal", path + "-shm"} {
		f, err := privfile.OpenOwned(p) // refuses what others can read
		if err != nil {
			t.Errorf("%s: %v", p, err)
			continue
		}
		f.Close()
	}
}
