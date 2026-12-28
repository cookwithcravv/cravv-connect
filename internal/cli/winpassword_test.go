package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/hello"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

const (
	windowsPrompt  = "password: Windows password (not your PIN): "
	noHelloText    = "Windows Hello is not set up or not available here. To set it up, add a PIN in Windows under Settings, Accounts, Sign-in options. On some PCs only the password works.\n"
	lastTryText    = "Incorrect password. After one more wrong password, no password is accepted for 30 minutes.\n"
	lockedText     = "error: too many wrong passwords: no password is accepted until 30 minutes after the last wrong one. Windows Hello still works if it is set up\n"
	addPINAdvice   = "Neither Windows Hello nor a password worked, so this PC is not paired. If Windows Hello is not set up, add a PIN in Windows under Settings, Accounts, Sign-in options. Then run setup again.\n"
	otherPrompt    = "password: Login password for this machine: "
	resumedMessage = "Kill switch is off. Traffic resumed.\n"
)

func TestPasswordQuestionPerSystem(t *testing.T) {
	for goos, want := range map[string]string{"windows": windowsPrompt, "darwin": otherPrompt, "linux": otherPrompt} {
		fd := newFakeDaemon(t)
		fd.withHello(hello.ErrUnavailable, nil)
		fd.goos = goos
		fd.reply(ipc.MethodResume, ipc.GateUnlock|ipc.GateAllowWhenKilled, nil)
		fd.start()
		r := fd.run(&fakePrompter{passwords: []string{"pw"}}, "resume")
		if r.stdout != resumedMessage || !slices.Equal(r.prompt.asked, []string{want}) {
			t.Errorf("%s: %q %q asked %q", goos, r.stdout, r.stderr, r.prompt.asked)
		}
	}
}

// The daemon takes no password after 2 wrong ones on Windows, so the command
// stops there too, and says so before the last try. Elsewhere it asks 3 times.
func TestWrongPasswordsPerSystem(t *testing.T) {
	const again = "Incorrect password, try again.\n"
	for goos, want := range map[string]struct {
		asked  int
		stderr string
	}{
		"windows": {2, lastTryText + lockedText},
		"darwin":  {3, again + again + "error: incorrect password\n"},
		"linux":   {3, again + again + "error: incorrect password\n"},
	} {
		fd := newFakeDaemon(t)
		fd.withHello(hello.ErrUnavailable, nil)
		fd.goos = goos
		fd.reply(ipc.MethodResume, ipc.GateUnlock|ipc.GateAllowWhenKilled, nil)
		fd.start()
		r := fd.run(&fakePrompter{passwords: []string{"1", "2", "3", "4"}}, "resume")
		if r.code != 1 || len(r.prompt.asked) != want.asked || r.stderr != want.stderr {
			t.Errorf("%s: %d, asked %d times, %q", goos, r.code, len(r.prompt.asked), r.stderr)
		}
	}
}

// Wrong passwords of an earlier command count, so the lock can come at once.
func TestLockedPasswordNamesTheTimeOnWindows(t *testing.T) {
	for goos, want := range map[string]string{"windows": lockedText, "linux": "error: too many failed password attempts; locked\n"} {
		fd := newFakeDaemon(t)
		fd.withHello(hello.ErrUnavailable, nil)
		fd.goos = goos
		fd.locked = true
		fd.reply(ipc.MethodResume, ipc.GateUnlock|ipc.GateAllowWhenKilled, nil)
		fd.start()
		if r := fd.run(&fakePrompter{passwords: []string{"pw", "pw"}}, "resume"); r.code != 1 || r.stderr != want || len(r.prompt.asked) != 1 {
			t.Errorf("%s: %d %q %q", goos, r.code, r.stderr, r.prompt.asked)
		}
	}
}

// Setup is where a person first finds out that nothing works for them.
func TestSetupSaysWhereToAddAPIN(t *testing.T) {
	for goos, advice := range map[string]string{"windows": addPINAdvice, "darwin": ""} {
		for name, args := range map[string][]string{
			"pair": {"--yes", "--pair", "--no-agents", "--relay", "https://relay.example.com"},
			"join": {"--yes", "--no-agents", "--join", codeFor(t, "https://relay.example.com")},
		} {
			fd := newFakeDaemon(t)
			fd.withHello(hello.ErrUnavailable, nil)
			fd.goos = goos
			fd.reply(ipc.MethodStatus, ipc.GateAllowWhenKilled, ipc.StatusResult{Version: BuildVersion(), RelayConnected: true, RelayURL: "https://relay.example.com"})
			fd.reply(ipc.MethodPairStart, ipc.GateUnlock, ipc.PairStartResult{})
			fd.reply(ipc.MethodJoinStart, ipc.GateUnlock, ipc.PendingPeerResult{})
			r := newSetupRigOn(t, fd)
			r.prompt.passwords = []string{"1", "2", "3"}
			if code := r.run(args...); code != 1 || strings.Contains(r.errb.String(), "PIN in Windows") != (advice != "") || !strings.Contains(r.errb.String(), advice) {
				t.Errorf("%s, %s: %d %q", goos, name, code, r.errb.String())
			}
		}
	}
}

// A question nobody could answer says nothing about the password.
func TestSetupWithoutAPersonSaysNothingAboutAPIN(t *testing.T) {
	fd := newFakeDaemon(t)
	fd.withHello(hello.ErrUnavailable, nil)
	fd.reply(ipc.MethodStatus, ipc.GateAllowWhenKilled, ipc.StatusResult{Version: BuildVersion(), RelayConnected: true, RelayURL: "https://relay.example.com"})
	fd.reply(ipc.MethodPairStart, ipc.GateUnlock, ipc.PairStartResult{})
	r := newSetupRigOn(t, fd)
	if code := r.run("--yes", "--pair", "--no-agents", "--relay", "https://relay.example.com"); code != 1 || strings.Contains(r.errb.String(), "Neither") {
		t.Fatalf("%d %q", code, r.errb.String())
	}
}

// Just Enter is no wrong password: the daemon does not count it, so nothing is
// locked and it is not asked again.
func TestNoPasswordGivenOnWindows(t *testing.T) {
	for _, tc := range []struct {
		typed  []string
		stderr string
	}{
		{[]string{"", "pw"}, "error: No password given.\n"},
		{[]string{"wrong", "", "pw"}, lastTryText + "error: No password given.\n"},
	} {
		fd := newFakeDaemon(t)
		fd.withHello(hello.ErrUnavailable, nil)
		fd.reply(ipc.MethodResume, ipc.GateUnlock|ipc.GateAllowWhenKilled, nil)
		fd.start()
		r := fd.run(&fakePrompter{passwords: slices.Clone(tc.typed)}, "resume")
		sent := strings.Count(strings.Join(fd.methods(), " "), ipc.MethodAuthUnlock)
		if r.code != 1 || r.stderr != tc.stderr || sent != len(tc.typed)-2 {
			t.Errorf("%q: %d %q, %d passwords sent", tc.typed, r.code, r.stderr, sent)
		}
	}
}
