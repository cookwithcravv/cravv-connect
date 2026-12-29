package sqlite

import (
	"os"
	"path/filepath"
	"testing"
)

// A drive letter must be in the path of the file: URL. Without a leading
// slash SQLite reads "C:" as a host name and refuses to open the file.
func TestFileURL(t *testing.T) {
	for _, c := range []struct{ goos, path, want string }{
		{"darwin", "/Users/a b/store.db", "file:///Users/a%20b/store.db?x=1"},
		{"linux", `/home/a\b/store.db`, "file:///home/a%5Cb/store.db?x=1"},
		{"windows", `C:\Users\a b\store.db`, "file:///C:/Users/a%20b/store.db?x=1"},
		{"windows", `C:\100%\a?b#c.db`, "file:///C:/100%25/a%3Fb%23c.db?x=1"},
		{"windows", `D:\Jörg\日本\store.db`, "file:///D:/J%C3%B6rg/%E6%97%A5%E6%9C%AC/store.db?x=1"},
		{"windows", `\\server\share\store.db`, "file:////server/share/store.db?x=1"},
		{"darwin", "/Users/Jörg/100%/a?b#c.db", "file:///Users/J%C3%B6rg/100%25/a%3Fb%23c.db?x=1"},
	} {
		if got := fileURL(c.goos, c.path, "x=1"); got != c.want {
			t.Errorf("fileURL(%s, %s) = %s, want %s", c.goos, c.path, got, c.want)
		}
	}
}

// The same characters in a real path: the database opens where it was asked
// for, and opens again. On Windows this also covers the drive letter.
func TestOpenPathWithSpecialCharacters(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a b #1 100% Jörg")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "store.db")
	for i := range 2 {
		db, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			err = db.SetSetting(t.Context(), "k", "v")
		} else if v, _, gerr := db.GetSetting(t.Context(), "k"); v != "v" {
			t.Errorf("reopened store has k = %q (%v)", v, gerr)
		}
		if cerr := db.Close(); err != nil || cerr != nil {
			t.Fatal(err, cerr)
		}
	}
}
