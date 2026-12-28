package cli

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

// signInEntry is the Windows sign-in entry around a fake daemon: Install and
// Uninstall change only the entry, Start starts the daemon, Stop does nothing.
type signInEntry struct {
	fd        *fakeDaemon
	installed bool
	err       error
	cannot    error // why Start does not work from here

	mu     sync.Mutex // the fake daemon answers in its own goroutine
	stop   func()
	events []string
}

func (s *signInEntry) log(e string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
}

func (s *signInEntry) taken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	got := strings.Join(s.events, " ")
	s.events = nil
	return got
}

func (s *signInEntry) Installed() bool { return s.installed }
func (s *signInEntry) Install(context.Context, string) error {
	s.log("install")
	s.installed = s.err == nil
	return s.err
}
func (s *signInEntry) Uninstall(context.Context) error {
	s.log("uninstall")
	s.installed = false
	return nil
}
func (s *signInEntry) Start(context.Context) error {
	s.log("start")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stop = s.fd.serve()
	return nil
}
func (s *signInEntry) CanStart() error            { return s.cannot }
func (s *signInEntry) Stop(context.Context) error { return nil }

func newSignIn(t *testing.T) (*signInEntry, *Env, func() string) {
	t.Helper()
	fd := newFakeDaemon(t)
	fd.setUp(t)
	e := &signInEntry{fd: fd}
	fd.reply(ipc.MethodStatus, ipc.GateAllowWhenKilled, ipc.StatusResult{})
	fd.handle(ipc.MethodDaemonShutdown, ipc.GateAllowWhenKilled, func(*ipc.ConnState, json.RawMessage) (any, error) {
		e.log("shutdown")
		e.mu.Lock()
		defer e.mu.Unlock()
		go e.stop()
		return nil, nil
	})
	env, out, _ := fd.env(&fakePrompter{}, "")
	env.Service, env.ServiceSetup = e, e
	env.Executable = func() (string, error) { return "/usr/local/bin/cravv-connect", nil }
	return e, env, func() string { s := out.String(); out.Reset(); return s }
}

func (s *signInEntry) check(t *testing.T, want string) {
	t.Helper()
	if got := s.taken(); got != want {
		t.Fatalf("events %q, want %q", got, want)
	}
}

const signInText = "The daemon is running and will start when you sign in to Windows.\n" +
	"Windows does not restart it after a crash: run `cravv-connect daemon start` if that happens.\n"

// daemonInstalled is what `daemon install` says first on this system.
var daemonInstalled = map[bool]string{
	true:  signInText,
	false: "Daemon installed as a login service and started.\n",
}[runtime.GOOS == "windows"]

func TestDaemonInstallOnWindows(t *testing.T) {
	ctx := context.Background()
	e, env, out := newSignIn(t)
	if err := installDaemon(ctx, env, "windows"); err != nil {
		t.Fatal(err)
	}
	e.check(t, "install start")
	if got := out(); got != signInText {
		t.Fatalf("%q", got)
	}
	// Again, for example after an update: the running daemon is replaced,
	// never joined by a second one.
	if err := installDaemon(ctx, env, "windows"); err != nil {
		t.Fatal(err)
	}
	e.check(t, "install shutdown start")
	// From SSH the daemon could not be started again, so it is not stopped.
	e.cannot = errors.New("no desktop session")
	if err := installDaemon(ctx, env, "windows"); !errors.Is(err, e.cannot) {
		t.Fatal(err)
	}
	e.check(t, "install")
	e.cannot = nil
	// A failed install leaves the running daemon alone.
	e.err = errors.New("no launcher")
	if err := installDaemon(ctx, env, "windows"); !errors.Is(err, e.err) {
		t.Fatal(err)
	}
	e.check(t, "install")
}

func TestDaemonUninstallOnWindowsStopsTheDaemon(t *testing.T) {
	ctx := context.Background()
	e, env, out := newSignIn(t)
	if err := installDaemon(ctx, env, "windows"); err != nil {
		t.Fatal(err)
	}
	e.taken()
	out()
	if err := uninstallDaemon(ctx, env, "windows"); err != nil {
		t.Fatal(err)
	}
	e.check(t, "uninstall shutdown")
	if got := out(); got != "The daemon no longer starts when you sign in to Windows.\nDaemon stopped.\n" {
		t.Fatalf("%q", got)
	}
	if err := uninstallDaemon(ctx, env, "windows"); err != nil {
		t.Fatal(err)
	}
	e.check(t, "uninstall")
	if got := out(); got != "The daemon no longer starts when you sign in to Windows.\nDaemon is not running.\n" {
		t.Fatalf("%q", got)
	}
}

func TestDaemonInstallHelp(t *testing.T) {
	for goos, want := range map[string]string{
		"darwin":  "Run the daemon at login (launchd on macOS, systemd on Linux) and start it now",
		"linux":   "Run the daemon at login (launchd on macOS, systemd on Linux) and start it now",
		"windows": "Start the daemon when you sign in to Windows, and start it now (not restarted after a crash)",
	} {
		if got := daemonInstallShort(goos); got != want {
			t.Errorf("%s: %q", goos, got)
		}
	}
}
