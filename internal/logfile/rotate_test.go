package logfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/privfile/privtest"
)

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRotatesAtSizeAndKeepsN(t *testing.T) {
	p := filepath.Join(t.TempDir(), "daemon.log")
	w, err := Open(p, 10, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"aaaa\n", "bbbb\n", "cccc\n", "dddd\n", "eeee\n", "ffff\n", "gggg\n"} {
		if _, err := w.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, p); got != "gggg\n" {
		t.Fatalf("current = %q", got)
	}
	if got := read(t, p+".1"); got != "eeee\nffff\n" {
		t.Fatalf(".1 = %q", got)
	}
	if got := read(t, p+".2"); got != "cccc\ndddd\n" {
		t.Fatalf(".2 = %q", got)
	}
	if _, err := os.Stat(p + ".3"); !os.IsNotExist(err) {
		t.Fatalf("kept more than 2 old files: %v", err)
	}
}

func TestReopenAppendsAndCountsExistingSize(t *testing.T) {
	p := filepath.Join(t.TempDir(), "daemon.log")
	os.WriteFile(p, []byte("12345678\n"), 0o600)
	w, err := Open(p, 10, 3)
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("next\n"))
	w.Close()
	if got := read(t, p+".1"); got != "12345678\n" {
		t.Fatalf(".1 = %q", got)
	}
	if got := read(t, p); got != "next\n" {
		t.Fatalf("current = %q", got)
	}
	privtest.Private(t, p)
}

func TestOversizeWriteGoesToAFreshFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "daemon.log")
	w, _ := Open(p, 4, 1)
	w.Write([]byte("ab\n"))
	big := strings.Repeat("x", 20) + "\n"
	if n, err := w.Write([]byte(big)); err != nil || n != len(big) {
		t.Fatalf("n=%d err=%v", n, err)
	}
	w.Close()
	if read(t, p) != big || read(t, p+".1") != "ab\n" {
		t.Fatalf("current %q, .1 %q", read(t, p), read(t, p+".1"))
	}
}

// Windows refuses to rename a file another program has open (someone
// following the log). The log keeps going in the same file, and once the
// rename works again no old file has been lost.
func TestKeepsLoggingWhileTheFileCannotBeRenamed(t *testing.T) {
	p := filepath.Join(t.TempDir(), "daemon.log")
	w, err := Open(p, 5, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.appendOnFail = true
	write := func(s string) {
		t.Helper()
		if n, err := w.Write([]byte(s)); err != nil || n != len(s) {
			t.Fatalf("write %q: n=%d err=%v", s, n, err)
		}
	}
	for _, s := range []string{"aaaa\n", "bbbb\n", "cccc\n"} {
		write(s)
	}
	w.rename = func(from, to string) error {
		if from == p {
			return errors.New("in use by another process")
		}
		return os.Rename(from, to)
	}
	for _, s := range []string{"d1\n", "d2\n", "d3\n", "d4\n"} {
		write(s)
	}
	if got := read(t, p); got != "cccc\nd1\nd2\nd3\nd4\n" {
		t.Fatalf("current = %q", got)
	}
	w.rename = os.Rename
	write("e\n")
	for name, want := range map[string]string{p: "e\n", p + ".1": "cccc\nd1\nd2\nd3\nd4\n", p + ".2": "bbbb\n", p + ".3": "aaaa\n"} {
		if got := read(t, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

// Elsewhere a failed rotation is reported to the caller, as before.
func TestFailedRotationIsAnError(t *testing.T) {
	w, err := Open(filepath.Join(t.TempDir(), "daemon.log"), 5, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.appendOnFail = false
	w.rename = func(string, string) error { return errors.New("no") }
	w.Write([]byte("aaaa\n"))
	if _, err := w.Write([]byte("bbbb\n")); err == nil || err.Error() != "no" {
		t.Fatalf("err = %v", err)
	}
}

// When even the reopen fails, the next write tries again. Only Close ends it.
func TestReopensAfterAFailedReopen(t *testing.T) {
	p := filepath.Join(t.TempDir(), "daemon.log")
	w, err := Open(p, 5, 3)
	if err != nil {
		t.Fatal(err)
	}
	w.appendOnFail = true
	w.rename = func(string, string) error { return errors.New("in use") }
	if _, err := w.Write([]byte("aaaa\n")); err != nil {
		t.Fatal(err)
	}
	openFile := w.openFile
	w.openFile = func(string, int) (*os.File, error) { return nil, errors.New("locked") }
	if _, err := w.Write([]byte("lost\n")); err == nil {
		t.Fatal("a write with no file open succeeded")
	}
	w.openFile = openFile
	if _, err := w.Write([]byte("bbbb\n")); err != nil {
		t.Fatalf("write after the file can be opened again: %v", err)
	}
	if got := read(t, p); got != "aaaa\nbbbb\n" {
		t.Fatalf("current = %q", got)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("x")); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("write after Close: %v", err)
	}
}

// A blocked rotation is tried again after the log grew by a tenth of its
// limit, not on every line.
func TestBlockedRotationIsNotTriedOnEveryWrite(t *testing.T) {
	w, err := Open(filepath.Join(t.TempDir(), "daemon.log"), 100, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	w.appendOnFail = true
	tries := 0
	w.rename = func(string, string) error { tries++; return errors.New("in use") }
	for range 50 + 10 { // 100 bytes fit; then 20 more
		if _, err := w.Write([]byte("x\n")); err != nil {
			t.Fatal(err)
		}
	}
	// At 100 bytes, and again once 10 more were written.
	if tries != 2 {
		t.Fatalf("%d tries, want 2", tries)
	}
}
