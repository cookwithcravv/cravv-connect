package daemon

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/privfile"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

func TestRemoveLeftoverWakeFiles(t *testing.T) {
	ctx := context.Background()
	svc, _, _, st := newSessionSvc(t)
	open := share(t, svc, 1, "open")
	away := share(t, svc, 2, "away")
	closed := share(t, svc, 3, "closed")
	if err := svc.Detach(ctx, away.Session.ID, 2); err != nil {
		t.Fatal(err)
	}
	if err := svc.Close(ctx, closed.Session.ID); err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	dir := filepath.Join(home, "wake")
	if err := privfile.MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	write := func(name, content string, age time.Duration) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := privfile.WriteFile(p, []byte(content)); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, start.Add(-age), start.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	id := func(c string) string { return "wake-" + strings.Repeat(c, 32) }
	write(id("a"), open.WakeToken+"\n", time.Hour)
	write(id("b"), away.WakeToken+"\n", time.Hour)
	write(id("c"), closed.WakeToken+"\n", time.Hour)
	write(id("d"), "", time.Hour)
	write(id("e"), closed.WakeToken+"\n", -time.Hour) // newer than the daemon
	write("wake-"+strings.Repeat("c", 31), closed.WakeToken+"\n", time.Hour)
	write("wake-"+strings.Repeat("G", 32), closed.WakeToken+"\n", time.Hour)
	write("notes.txt", "mine", time.Hour)
	if err := os.Mkdir(filepath.Join(dir, id("f")), 0o700); err != nil {
		t.Fatal(err)
	}

	left := func() string {
		t.Helper()
		es, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range es {
			names = append(names, e.Name())
		}
		return strings.Join(names, " ")
	}
	all := left()
	log := slog.New(slog.DiscardHandler)
	for _, goos := range []string{"darwin", "linux"} {
		removeLeftoverWakeFiles(ctx, goos, home, start, st, log)
	}
	// A store that cannot answer proves nothing about a token.
	removeLeftoverWakeFiles(ctx, "windows", home, start, brokenWakeStore{st}, log)
	if got := left(); got != all {
		t.Fatalf("left  %s\nwant %s", got, all)
	}

	removeLeftoverWakeFiles(ctx, "windows", home, start, st, log)
	want := all
	for _, gone := range []string{id("c"), id("d")} {
		want = strings.Replace(want, gone+" ", "", 1)
	}
	if got := left(); got != want {
		t.Fatalf("left  %s\nwant %s", got, want)
	}
	// No folder yet: nothing to do.
	removeLeftoverWakeFiles(ctx, "windows", t.TempDir(), start, st, log)
}

type brokenWakeStore struct{ store.Store }

func (brokenWakeStore) SharedByWakeHash(context.Context, string) (store.SharedSession, error) {
	return store.SharedSession{}, errors.New("disk I/O error")
}

// A starting daemon clears leftovers on Windows, and only there.
func TestDaemonStartClearsWakeFilesOnWindows(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "wake", "wake-"+strings.Repeat("a", 32))
	if err := privfile.MkdirAll(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	if err := privfile.WriteFile(path, []byte("no-such-token\n")); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	defer d2NewDaemon(t, home, &d2Relay{}).Close()
	_, err := os.Stat(path)
	if removed := errors.Is(err, os.ErrNotExist); removed != (runtime.GOOS == "windows") {
		t.Fatalf("removed %v on %s", removed, runtime.GOOS)
	}
}
