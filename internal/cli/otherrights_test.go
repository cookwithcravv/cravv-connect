package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

// refusingCaller is a connection to a daemon that runs with other rights: it
// opens, and every call ends without an answer.
type refusingCaller struct{}

func (refusingCaller) Call(context.Context, string, any, any) error { return ipc.ErrOtherRights }
func (refusingCaller) Close() error                                 { return nil }

// install.ps1 looks for the start of this text: see scripts/install_ps1_test.go.
const otherRightsStderr = "error: the daemon is running with other rights than this window, so it refuses this command. " +
	"Run it in a normal PowerShell window, not as administrator (or in the kind of window that started the daemon).\n"

const foreignPipeStderr = "error: another user's program on this PC holds the name of cravv-connect's local connection, " +
	"so the daemon can be neither reached nor started. Nothing was sent to that program. " +
	"This is not normal: restart the PC, and check it for unwanted programs if it happens again.\n"

func TestDaemonThatCannotBeReached(t *testing.T) {
	t.Run("other rights", func(t *testing.T) {
		testUnreachable(t, func(context.Context) (Caller, error) { return refusingCaller{}, nil }, otherRightsStderr)
	})
	t.Run("foreign pipe", func(t *testing.T) {
		testUnreachable(t, func(context.Context) (Caller, error) { return nil, ipc.ErrForeignPipe }, foreignPipeStderr)
	})
}

// A pipe that exists but accepts nobody is most likely a daemon that starts or
// hangs. stop and status must not call that "not running": install.ps1 goes on
// with the update in either case, but only then tells the person that the
// daemon may still run the old version.
func TestStopAndStatusWithASilentDaemon(t *testing.T) {
	for _, name := range []string{"stop", "status"} {
		_, env, out := newSignIn(t)
		var errb strings.Builder
		env.Stderr = &errb
		env.Dial = func(context.Context) (Caller, error) { return nil, ipc.ErrNoAnswer }
		if code := Main([]string{"daemon", name}, env); code != 1 || out() != "" || errb.String() != "error: "+noAnswerText+"\n" {
			t.Errorf("%s: %d, %q", name, code, errb.String())
		}
	}
}

// Access denied may be this program's own sandbox: no word of unwanted programs.
func TestNoAccessNamesTheSandbox(t *testing.T) {
	if got := userMessage(ipc.ErrNoAccess); got != ipc.ErrNoAccess.Error()+". Run this command in a normal terminal window." {
		t.Error(got)
	}
}

func testUnreachable(t *testing.T, dial func(context.Context) (Caller, error), wantStderr string) {
	windowsOnly := map[string]func(*Env) error{
		"install":   func(env *Env) error { return installDaemon(context.Background(), env, "windows") },
		"uninstall": func(env *Env) error { return uninstallDaemon(context.Background(), env, "windows") },
	}
	for _, args := range [][]string{
		{"daemon", "start"}, {"daemon", "stop"}, {"daemon", "status"}, {"daemon", "install"}, {"daemon", "uninstall"},
		{"setup", "--yes", "--no-agents"},
		{"setup", "--yes", "--no-agents", "--reset", "--relay", "https://relay.example.com"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			e, env, out := newSignIn(t)
			e.installed = true
			var errb strings.Builder
			env.Stderr = &errb
			env.Dial = dial
			env.GOOS = "windows" // these daemons exist only there
			env.Setup = &fakeSystem{healthy: map[string]bool{"https://relay.example.com": true}}
			env.Spawn = func(string, []string, string) (<-chan struct{}, error) {
				t.Error("a second daemon was started")
				return nil, os.ErrInvalid
			}
			cfgPath := filepath.Join(e.fd.home, "config.toml")
			before, _ := os.ReadFile(cfgPath)
			if run := windowsOnly[args[len(args)-1]]; run != nil {
				err := run(env)
				if err == nil {
					t.Fatal("no error")
				}
				errb.WriteString("error: " + userMessage(err) + "\n")
			} else if code := Main(args, env); code != 1 {
				t.Fatalf("exit %d", code)
			}
			wantOut, wantEvents := "", ""
			// Another user's program says nothing about our daemon, so the
			// entry can still be removed.
			if args[len(args)-1] == "uninstall" && wantStderr == foreignPipeStderr {
				wantOut, wantEvents = "The daemon no longer starts when you sign in to Windows.\n", "uninstall"
			}
			if got := out(); errb.String() != wantStderr || got != wantOut {
				t.Fatalf("stderr %q, stdout %q", errb.String(), got)
			}
			e.check(t, wantEvents)
			if after, _ := os.ReadFile(cfgPath); string(after) != string(before) {
				t.Fatal("the config changed")
			}
		})
	}
}

// A daemon that starts to refuse while another command waits for it (someone
// started one in another kind of window) ends the wait at once.
func TestStartDaemonMeetsOneWithOtherRights(t *testing.T) {
	e, env, _ := newSignIn(t)
	dials := 0
	env.Dial = func(context.Context) (Caller, error) {
		if dials++; dials == 1 {
			return nil, ipc.ErrDaemonNotRunning
		}
		return refusingCaller{}, nil
	}
	env.Spawn = func(string, []string, string) (<-chan struct{}, error) { return make(chan struct{}), nil }
	if err := startDaemon(context.Background(), env); err == nil || userMessage(err) != otherRightsText {
		t.Fatal(err)
	}
	e.check(t, "")
}

// silentCaller is a connection to a daemon that accepts and never answers.
type silentCaller struct{ calls *int }

func (c silentCaller) Call(ctx context.Context, _ string, _, _ any) error {
	*c.calls++
	<-ctx.Done()
	return ctx.Err()
}
func (silentCaller) Close() error { return nil }

// The check that setup starts with on Windows must not hang on such a daemon.
// Elsewhere setup asks the daemon nothing before it needs it.
func TestSetupDoesNotHangOnASilentDaemon(t *testing.T) {
	defer func(d time.Duration) { setupCheckWait = d }(setupCheckWait)
	setupCheckWait = 50 * time.Millisecond
	for goos, want := range map[string]struct {
		calls  int
		stderr string
	}{
		"windows": {1, "error: " + noAnswerText + "\n"},
		"darwin":  {0, "error: setup --join needs a join code (cravv-join:...): run `cravv-connect pair` on the other machine to show one\n"},
		"linux":   {0, "error: setup --join needs a join code (cravv-join:...): run `cravv-connect pair` on the other machine to show one\n"},
	} {
		_, env, _ := newSignIn(t)
		var errb strings.Builder
		calls := 0
		env.GOOS, env.Stderr = goos, &errb
		env.Dial = func(context.Context) (Caller, error) { return silentCaller{&calls}, nil }
		done := make(chan int, 1)
		go func() { done <- Main([]string{"setup", "--join", "nonsense"}, env) }()
		select {
		case code := <-done:
			if code != 1 || calls != want.calls || errb.String() != want.stderr {
				t.Errorf("%s: %d, %d calls, %q", goos, code, calls, errb.String())
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: setup hangs", goos)
		}
	}
}

// A daemon that hangs keeps the new one from starting. The person hears of
// the old one, not of the new one's end.
func TestStartMeetsASilentDaemon(t *testing.T) {
	defer func(d time.Duration) { startWait = d }(startWait)
	startWait = 300 * time.Millisecond
	for _, installed := range []bool{false, true} { // true: nobody sees the new daemon end
		e, env, out := newSignIn(t)
		e.installed = installed
		env.Service = silentStart{e}
		var errb strings.Builder
		env.Stderr = &errb
		env.Dial = func(context.Context) (Caller, error) { return nil, ipc.ErrNoAnswer }
		env.Spawn = func(string, []string, string) (<-chan struct{}, error) {
			exited := make(chan struct{})
			close(exited)
			return exited, nil
		}
		if code := Main([]string{"daemon", "start"}, env); code != 1 || out() != "" || errb.String() != "error: "+noAnswerText+"\n" {
			t.Errorf("entry %v: %d, %q", installed, code, errb.String())
		}
	}
}

// silentStart is a sign-in entry whose daemon does not come up.
type silentStart struct{ *signInEntry }

func (silentStart) Start(context.Context) error { return nil }

// A daemon that hangs still holds the store. A reset must not write a new
// configuration under it, whether it hangs from the start or only later.
func TestResetStopsAtASilentDaemon(t *testing.T) {
	const other = "https://other.example.com"
	for _, answers := range []int{0, 1} {
		r := newSetupRig(t, connected)
		r.configure(t, "https://relay.example.com")
		r.daemon.up()
		r.sys.healthy[other] = true
		r.env.GOOS = "windows"
		dial, left := r.env.Dial, answers
		r.env.Dial = func(ctx context.Context) (Caller, error) {
			if left--; left < 0 {
				return nil, ipc.ErrNoAnswer
			}
			return dial(ctx)
		}
		code := r.run("--yes", "--reset", "--relay", other, "--no-agents")
		if code != 1 || r.errb.String() != "error: "+noAnswerText+"\n" || r.config(t).RelayURL != "https://relay.example.com" || len(r.daemon.events) != 0 {
			t.Errorf("%d answers: %d %q, relay %s, service %v", answers, code, r.errb.String(), r.config(t).RelayURL, r.daemon.events)
		}
	}
}
