package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/ipc"
	"github.com/cookwithcravv/cravv-connect/internal/store"
	"github.com/spf13/cobra"
)

// signInEntry is the Windows sign-in entry around a fake daemon: Install and
// Uninstall change only the entry, Start starts the daemon, Stop does nothing.
type signInEntry struct {
	fd        *fakeDaemon
	installed bool
	err       error
	cannot    error // why Start does not work from here
	// cannotInstalled is why Start does not work once the entry exists.
	cannotInstalled error
	off             bool // turned off in Task Manager
	problem         error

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
func (s *signInEntry) CanStart() error {
	if s.installed && s.cannotInstalled != nil {
		return s.cannotInstalled
	}
	return s.cannot
}
func (s *signInEntry) CanInstall(string) error    { return s.cannotInstalled }
func (s *signInEntry) TurnedOff() bool            { return s.off }
func (s *signInEntry) Problem() error             { return s.problem }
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

const turnedOffText = "it will not start when you sign in to Windows: cravv-connect is turned off in Task Manager under Startup apps. Turn it on there."

// Windows keeps an entry the user turned off, so nothing is promised then.
func TestDaemonInstallWithTheEntryTurnedOff(t *testing.T) {
	ctx := context.Background()
	e, env, out := newSignIn(t)
	e.off = true
	if err := installDaemon(ctx, env, "windows"); err != nil {
		t.Fatal(err)
	}
	if got := out(); !strings.HasPrefix(got, "The daemon is running, but "+turnedOffText+"\n") || strings.Contains(got, "will start") {
		t.Fatalf("%q", got)
	}
	e.cannot = errors.New("no desktop session")
	if err := installDaemon(ctx, env, "windows"); err == nil || !strings.Contains(err.Error(), "turned off") || strings.Contains(err.Error(), "will start") {
		t.Fatal(err)
	}
}

// A daemon that could not be started again is never stopped.
func TestOutdatedDaemonIsKeptWhenItCannotRestart(t *testing.T) {
	for name, breakIt := range map[string]func(*signInEntry){
		"no desktop session": func(e *signInEntry) { e.cannot = errors.New("no desktop session") },
		"no entry, from SSH": func(e *signInEntry) { e.installed, e.cannot = false, errors.New("no desktop session") },
		"config does not load": func(e *signInEntry) {
			if err := os.WriteFile(filepath.Join(e.fd.home, "config.toml"), []byte("broken\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, env, _ := newSignIn(t) // reports no version, so it counts as outdated
			e.installed = true
			e.Start(context.Background())
			e.taken()
			breakIt(e)
			if restarted, err := restartOutdated(context.Background(), env); err == nil || restarted {
				t.Fatalf("restarted %v, %v", restarted, err)
			}
			e.check(t, "")
			if !daemonUp(context.Background(), env) {
				t.Fatal("the daemon is gone")
			}
		})
	}
}

// With its own CRAVV_HOME and no entry a daemon may start over SSH, but not
// once setup has installed the entry. Setup finds out before it changes
// anything.
func TestSetupThatCannotStartAfterInstallChangesNothing(t *testing.T) {
	const relay = "https://relay.example.com"
	for name, c := range map[string]struct {
		args                []string
		configured, running bool
		wantErr             string
	}{
		"reset":              {[]string{"--reset", "--relay", relay}, true, true, "Nothing changed: this machine still uses relay https://relay.test"},
		"reset, not running": {[]string{"--reset", "--relay", relay}, true, false, "Nothing changed: this machine still uses relay https://relay.test"},
		"first setup":        {[]string{"--relay", relay}, false, false, "no desktop session"},
		"daemon not running": {nil, true, false, "no desktop session"},
	} {
		t.Run(name, func(t *testing.T) {
			e, env, _ := newSignIn(t)
			var errb strings.Builder
			env.Stderr = &errb
			env.Setup = &fakeSystem{healthy: map[string]bool{relay: true}}
			env.OpenSettings = func(string) (store.SettingsStore, func() error, error) {
				return mapSettings{}, func() error { return nil }, nil
			}
			e.cannotInstalled = errors.New("no desktop session")
			cfgPath := filepath.Join(e.fd.home, "config.toml")
			if !c.configured {
				if err := os.Remove(cfgPath); err != nil {
					t.Fatal(err)
				}
			}
			if c.running {
				e.Start(context.Background())
				e.taken()
			}
			before, _ := os.ReadFile(cfgPath)
			if code := Main(append([]string{"setup", "--yes", "--no-agents"}, c.args...), env); code != 1 ||
				!strings.Contains(errb.String(), "no desktop session") || !strings.Contains(errb.String(), c.wantErr) {
				t.Fatalf("exit %d, stderr %q", code, errb.String())
			}
			e.check(t, "")
			if after, _ := os.ReadFile(cfgPath); string(after) != string(before) {
				t.Fatalf("config is now %q", after)
			}
			if up := daemonUp(context.Background(), env); up != c.running {
				t.Fatalf("daemon runs: %v, want %v", up, c.running)
			}
		})
	}
}

// The last check, right before the stop.
func TestStopForResetChecksFirst(t *testing.T) {
	e, env, _ := newSignIn(t)
	e.Start(context.Background())
	e.taken()
	e.cannotInstalled = errors.New("no desktop session")
	s := &setup{ctx: context.Background(), env: env, w: env.Stdout, resetting: true}
	if err := s.stopForReset(); !errors.Is(err, e.cannotInstalled) || s.stopped {
		t.Fatalf("stopForReset = %v, stopped %v", err, s.stopped)
	}
	e.check(t, "")
}

func TestDaemonStartRefusedWithoutADesktop(t *testing.T) {
	e, env, _ := newSignIn(t)
	e.cannot = errors.New("no desktop session")
	env.Spawn = func(string, []string, string) (<-chan struct{}, error) {
		t.Error("a daemon was started")
		return nil, errors.New("no")
	}
	if err := startDaemon(context.Background(), env); !errors.Is(err, e.cannot) {
		t.Fatal(err)
	}
}

// The entry does not manage the process, so only the connection says whether
// a daemon runs. The pid in a stale file may be anyone's by now.
func TestDaemonStopWithEntryAndStalePID(t *testing.T) {
	e, env, out := newSignIn(t)
	e.installed = true
	if err := os.WriteFile(filepath.Join(e.fd.home, "daemon.pid"), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if code := Main([]string{"daemon", "stop"}, env); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got := out(); got != "Daemon is not running.\n" || time.Since(start) > 5*time.Second {
		t.Fatalf("%q after %v", got, time.Since(start))
	}
}

func TestDaemonStatusReportsABrokenEntry(t *testing.T) {
	e, env, out := newSignIn(t)
	e.problem = errors.New("the launcher is missing")
	Main([]string{"daemon", "status"}, env)
	if got := out(); got != "Daemon is not running.\nWarning: the launcher is missing\n" {
		t.Fatalf("%q", got)
	}
	e.Start(context.Background())
	Main([]string{"daemon", "status"}, env)
	if got := out(); got != "Daemon is running (relay offline).\nWarning: the launcher is missing\n" {
		t.Fatalf("%q", got)
	}
	e.problem = nil
	Main([]string{"daemon", "status"}, env)
	if got := out(); got != "Daemon is running (relay offline).\n" {
		t.Fatalf("%q", got)
	}
}

// Help names what this system really has.
func TestServiceHelpTexts(t *testing.T) {
	fd := newFakeDaemon(t)
	env, _, _ := fd.env(&fakePrompter{}, "")
	root := NewRoot(env)
	if runtime.GOOS != "windows" {
		for path, want := range map[string]string{
			"daemon start":     "Start the daemon (through launchd or systemd when installed); restarts one of another version",
			"daemon uninstall": "Stop the daemon and remove the login service",
		} {
			if c, _, err := root.Find(strings.Fields(path)); err != nil || c.Short != want {
				t.Errorf("%s: %q, %v", path, c.Short, err)
			}
		}
		c, _, _ := root.Find([]string{"setup"})
		if want := "Set this machine up step by step: the relay (or a LAN test relay), init, the daemon as a login service,\n" +
			"the agent integrations, and pairing a device. Run it again at any time: it shows what is set up and\n" +
			"offers the missing steps. On another machine, use `cravv-connect setup --join <code>` with the join\n" +
			"code this machine shows."; c.Long != want {
			t.Errorf("setup: %q", c.Long)
		}
		return
	}
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		for _, w := range []string{"launchd", "systemd", "login service"} {
			if strings.Contains(c.Short+c.Long, w) {
				t.Errorf("%s: help names %s", c.CommandPath(), w)
			}
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
}
