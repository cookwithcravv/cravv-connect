package privfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenOwnedRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "wake")
	if err := WriteFile(good, []byte("token")); err != nil {
		t.Fatal(err)
	}
	f, err := OpenOwned(good)
	if err != nil {
		t.Fatalf("a private file of ours: %v", err)
	}
	f.Close()
	link := filepath.Join(dir, "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	if f, err := OpenOwned(link); err == nil || !strings.Contains(err.Error(), "is a symbolic link") {
		t.Fatalf("OpenOwned(link) = %v, %v", f, err)
	}
}

func TestOpenOwnedRefusesDirectory(t *testing.T) {
	sub := filepath.Join(t.TempDir(), "sub")
	if err := MkdirAll(sub); err != nil {
		t.Fatal(err)
	}
	if f, err := OpenOwned(sub); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("OpenOwned(folder) = %v, %v", f, err)
	}
}

func TestOpenOwnedMissingFile(t *testing.T) {
	if _, err := OpenOwned(filepath.Join(t.TempDir(), "none")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
	}
}

func TestOpenFileFlags(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if _, err := OpenFile(p, os.O_WRONLY); !os.IsNotExist(err) {
		t.Fatalf("open without O_CREATE: %v", err)
	}
	if err := WriteFile(p, []byte("long content")); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL); !os.IsExist(err) {
		t.Fatalf("O_EXCL on an existing file: %v", err)
	}
	if err := WriteFile(p, []byte("one")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		f, err := OpenFile(p, os.O_WRONLY|os.O_APPEND|os.O_CREATE)
		if err != nil {
			t.Fatal(err)
		}
		if fi, err := f.Stat(); err != nil || fi.Size() == 0 {
			t.Fatalf("stat: %v %v", fi, err)
		}
		if err := ProtectOpen(f); err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("+"); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "one++" {
		t.Fatalf("content %q, %v", b, err)
	}
}

// Unlike MkdirAll, an existing folder or a missing parent is an error.
func TestMkdirIsExclusive(t *testing.T) {
	dir := t.TempDir()
	if err := Mkdir(filepath.Join(dir, "a")); err != nil {
		t.Fatal(err)
	}
	if err := Mkdir(filepath.Join(dir, "a")); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("again: %v", err)
	}
	if err := Mkdir(filepath.Join(dir, "b", "c")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("without a parent: %v", err)
	}
}

func TestMkdirAllOverAFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := WriteFile(p, nil); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{p, filepath.Join(p, "sub")} {
		if err := MkdirAll(dir); err == nil {
			t.Fatalf("MkdirAll(%s) succeeded", dir)
		}
	}
}
