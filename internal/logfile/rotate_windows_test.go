package logfile

import (
	"os"
	"path/filepath"
	"testing"
)

// The real thing: another program has daemon.log open while it rotates.
func TestRotatesAroundAnOpenReader(t *testing.T) {
	p := filepath.Join(t.TempDir(), "daemon.log")
	w, err := Open(p, 5, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.Write([]byte("aaaa\n")); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"bbbb\n", "cccc\n"} {
		if _, err := w.Write([]byte(s)); err != nil {
			t.Fatalf("write while the log is open elsewhere: %v", err)
		}
	}
	reader.Close()
	if _, err := w.Write([]byte("dddd\n")); err != nil {
		t.Fatal(err)
	}
	if got := read(t, p); got != "dddd\n" {
		t.Fatalf("current = %q", got)
	}
	if got := read(t, p+".1"); got != "aaaa\nbbbb\ncccc\n" {
		t.Fatalf(".1 = %q", got)
	}
}
