package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/approve"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/hello"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

// withHello adds Windows Hello to a fake Windows machine: approval.start
// answers with startErr, approval.wait with waitErr.
func (fd *fakeDaemon) withHello(startErr, waitErr error) {
	fd.goos, fd.console = "windows", &fakeConsole{}
	var asked ipc.ApprovalStartParams
	fd.handle(ipc.MethodApprovalStart, ipc.GateAllowWhenKilled, func(_ *ipc.ConnState, p json.RawMessage) (any, error) {
		if startErr != nil {
			return nil, startErr
		}
		asked = ipc.ApprovalStartParams{}
		return ipc.ApprovalStartResult{ID: "A1", Number: "4821"}, json.Unmarshal(p, &asked)
	})
	fd.handle(ipc.MethodApprovalWait, ipc.GateAllowWhenKilled, func(cs *ipc.ConnState, _ json.RawMessage) (any, error) {
		if waitErr != nil {
			return nil, waitErr
		}
		// As the daemon does: exactly this call, once.
		canonical, err := fd.srv.Canonical(asked.Method, asked.Params)
		if err != nil {
			return nil, err
		}
		cs.Grant(asked.Method, canonical, func(context.Context) (ipc.Approved, error) { return ipc.Approved{Params: canonical}, nil }, ipc.GrantTTL)
		return nil, nil
	})
	fd.srv.RegisterApprovable(ipc.MethodResume, func() any { return new(ipc.Empty) })
	fd.srv.RegisterApprovable(ipc.MethodPairFinalize, func() any { return new(ipc.PairFinalizeParams) })
	fd.srv.RegisterApprovable(ipc.MethodAllowPathAdd, func() any { return new(ipc.AllowPathParams) })
	fd.srv.RegisterApprovable(ipc.MethodResetIdentity, func() any { return new(ipc.Empty) })
}

func passwordsAsked(p *fakePrompter) int {
	return strings.Count(strings.Join(p.asked, "\n"), "password: ")
}

func TestHelloInsteadOfThePassword(t *testing.T) {
	fd := newFakeDaemon(t)
	fd.withHello(nil, nil)
	fd.reply(ipc.MethodAllowPathAdd, ipc.GateUnlock, nil)
	fd.start()
	r := fd.run(nil, "allow-path", abs("/data/models"))
	if r.code != 0 || r.stdout != "Agents may now send files from "+abs("/data/models")+".\n" || r.stderr != "" {
		t.Fatalf("%d %q %q", r.code, r.stdout, r.stderr)
	}
	if got := fd.console.String(); got != "Approve in the Windows Hello prompt. It must show the number 4821.\n" || !fd.console.closed {
		t.Fatalf("console %q, closed %v", got, fd.console.closed)
	}
	if got := fd.params(ipc.MethodApprovalStart); got != `{"method":"allow_path.add","params":{"path":"`+absJSON("/data/models")+`"}}` {
		t.Fatalf("approval.start %s", got)
	}
	if got := fd.params(ipc.MethodApprovalWait); got != `{"id":"A1"}` {
		t.Fatalf("approval.wait %s", got)
	}
	if len(r.prompt.asked) != 0 || slices.Contains(fd.methods(), ipc.MethodAuthUnlock) {
		t.Fatalf("asked %q, calls %v", r.prompt.asked, fd.methods())
	}
}

// Each approval is for one call, so a second gated call gets its own prompt.
func TestHelloForResetIdentity(t *testing.T) {
	fd := newFakeDaemon(t)
	fd.withHello(nil, nil)
	fd.reply(ipc.MethodStatus, ipc.GateAllowWhenKilled, ipc.StatusResult{MachineID: "abcdefghijklmnopqrstuvwxyz"})
	fd.reply(ipc.MethodResetIdentity, ipc.GateUnlock, ipc.ResetIdentityResult{})
	fd.start()
	r := fd.run(&fakePrompter{lines: []string{"abcdefghijklmnop"}}, "reset-identity")
	if r.code != 0 || !strings.Contains(r.stdout, "Identity reset.") || passwordsAsked(r.prompt) != 0 {
		t.Fatalf("%d %q %q %q", r.code, r.stdout, r.stderr, r.prompt.asked)
	}
}

// Nobody would see the prompt's number: an agent, a script, Git Bash's own
// window. Then no prompt is started, whatever the daemon offers.
func TestNoHelloWithoutAConsole(t *testing.T) {
	for name, console := range map[string]func() (io.WriteCloser, error){
		"none":     nil,
		"no input": func() (io.WriteCloser, error) { return nil, ErrNoTerminal },
	} {
		t.Run(name, func(t *testing.T) {
			fd := newFakeDaemon(t)
			fd.withHello(nil, nil)
			fd.reply(ipc.MethodResume, ipc.GateUnlock|ipc.GateAllowWhenKilled, nil)
			fd.start()
			env, _, _ := fd.env(&fakePrompter{}, "")
			env.Console = console
			if code := Main([]string{"resume"}, env); code != 1 {
				t.Errorf("code %d", code)
			}
			if slices.Contains(fd.methods(), ipc.MethodApprovalStart) {
				t.Fatal("a prompt was started without a person's console")
			}
		})
	}
}

// Everywhere but on Windows nothing about it changes, not even the calls.
func TestNoHelloOutsideWindows(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		fd := newFakeDaemon(t)
		fd.withHello(nil, nil)
		fd.goos = goos
		fd.reply(ipc.MethodResume, ipc.GateUnlock|ipc.GateAllowWhenKilled, nil)
		fd.start()
		r := fd.run(&fakePrompter{passwords: []string{"pw"}}, "resume")
		if r.stdout != "Kill switch is off. Traffic resumed.\n" || r.stderr != "" || fd.console.Len() != 0 {
			t.Errorf("%s: %q %q %q", goos, r.stdout, r.stderr, fd.console.String())
		}
		if got, want := fd.methods(), []string{ipc.MethodAuthUnlock, ipc.MethodResume}; !slices.Equal(got, want) {
			t.Errorf("%s: calls %v", goos, got)
		}
	}
}

func TestPasswordWhenHelloDoesNotWork(t *testing.T) {
	const number = "Approve in the Windows Hello prompt. It must show the number 4821.\n"
	for _, tc := range []struct {
		name        string
		start, wait error
		console     string
	}{
		{"unavailable", hello.ErrUnavailable, nil, noHelloText},
		{"blocked", approve.ErrBlocked, nil, "Too many Windows Hello prompts were not approved, so there are none for up to 15 minutes. Use your password instead.\n"},
		{"busy", hello.ErrBusy, nil, "Another Windows Hello prompt is open or was just closed. If a Windows Hello prompt is open now, cancel it. It is not yours. Use your password instead.\n"},
		{"too long", approve.ErrTooLong, nil, "Windows Hello cannot show all of this exactly as it is, so approving it needs your Windows password. " +
			"With only a PIN you cannot approve it on this PC yet.\n"},
		{"cancelled", nil, hello.ErrCancelled, number + "The Windows Hello prompt was not approved. Use your password instead.\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fd := newFakeDaemon(t)
			fd.withHello(tc.start, tc.wait)
			fd.reply(ipc.MethodResume, ipc.GateUnlock|ipc.GateAllowWhenKilled, nil)
			fd.start()
			r := fd.run(&fakePrompter{passwords: []string{"pw"}}, "resume")
			if r.code != 0 || r.stdout != "Kill switch is off. Traffic resumed.\n" || passwordsAsked(r.prompt) != 1 {
				t.Fatalf("%d %q %q %q", r.code, r.stdout, r.stderr, r.prompt.asked)
			}
			if got := fd.console.String(); got != tc.console {
				t.Fatalf("console %q", got)
			}
		})
	}
}

// A call that would fail anyway, or that changed after the approval, is an
// error. The password must not carry it through.
func TestNoPasswordWhenTheCallItselfIsRefused(t *testing.T) {
	refused := errors.New("no such thing")
	for name, errs := range map[string][2]error{"before": {refused, nil}, "after": {nil, refused}} {
		fd := newFakeDaemon(t)
		fd.withHello(errs[0], errs[1])
		fd.reply(ipc.MethodResume, ipc.GateUnlock|ipc.GateAllowWhenKilled, nil)
		fd.start()
		if r := fd.run(&fakePrompter{passwords: []string{"pw"}}, "resume"); r.code != 1 || !strings.Contains(r.stderr, "no such thing") || len(r.prompt.asked) != 0 {
			t.Errorf("%s: %d %q %q", name, r.code, r.stderr, r.prompt.asked)
		}
	}
}

// pair.await follows an approved pair.start and cannot be approved itself.
func TestAwaitIsNeverAskedAbout(t *testing.T) {
	fd := newFakeDaemon(t)
	fd.withHello(nil, nil)
	fd.reply(ipc.MethodPairStart, ipc.GateNone, ipc.PairStartResult{PendingID: "P1", Code: "CRAVV-7K3F-9QXM-TR2A"})
	fd.reply(ipc.MethodPairAwait, ipc.GateUnlock, ipc.PendingPeerResult{PendingID: "P1", SuggestedName: "mac", MachineID: "m"})
	fd.reply(ipc.MethodPairFinalize, ipc.GateUnlock, ipc.PairFinalizeResult{Alias: "mac"})
	fd.start()
	r := fd.run(&fakePrompter{passwords: []string{"pw"}, lines: []string{""}}, "pair")
	if r.code != 0 || slices.Contains(fd.methods(), ipc.MethodApprovalStart) {
		t.Fatalf("%d %q %v", r.code, r.stderr, fd.methods())
	}
}

func TestStatusShowsHowToApprove(t *testing.T) {
	fd := newFakeDaemon(t)
	st := ipc.StatusResult{Approval: []string{"hello", "password"}}
	fd.handle(ipc.MethodStatus, ipc.GateAllowWhenKilled, func(*ipc.ConnState, json.RawMessage) (any, error) { return st, nil })
	fd.start()
	if r := fd.run(nil, "status"); !strings.Contains(r.stdout, "\nApprove by:  Windows Hello, password\n") {
		t.Fatalf("%q", r.stdout)
	}
	st.Approval = nil
	if r := fd.run(nil, "status"); strings.Contains(r.stdout, "Approve by") {
		t.Fatalf("%q", r.stdout)
	}
}

// On Windows an offer is refused before anything is asked or called.
func TestOffersAreRefusedOnWindowsBeforeAnyQuestion(t *testing.T) {
	const want = "managed sessions are not available on Windows yet"
	fd := newFakeDaemon(t)
	fd.withHello(nil, nil)
	fd.reply(ipc.MethodOffersSet, ipc.GateUnlock, ipc.OfferView{})
	fd.reply(ipc.MethodOffersRemove, ipc.GateUnlock, nil)
	fd.start()
	for _, args := range [][]string{
		{"offers", "set", "mac", "x", "--folder", "f", "--permission", "messages"},
		{"offers", "set", "mac", "x", "--folder", "f", "--permission", "tasks-auto", "--mode", "shell"},
		{"offers", "remove", "mac", "x"},
	} {
		r := fd.run(&fakePrompter{lines: []string{"shell"}, passwords: []string{"pw"}}, args...)
		if r.code != 1 || !strings.Contains(r.stderr, want) || r.stdout != "" || len(r.prompt.asked) != 0 {
			t.Errorf("%v: %d %q %q %q", args, r.code, r.stdout, r.stderr, r.prompt.asked)
		}
	}
	if got := fd.methods(); len(got) != 0 {
		t.Errorf("calls %v", got)
	}
}

// Nothing to turn off is no error, as with the password.
func TestResumeWhenNotKilledOnWindows(t *testing.T) {
	fd := newFakeDaemon(t)
	fd.withHello(fmt.Errorf("the kill switch is not on: %w", core.ErrBadTransition), nil)
	fd.reply(ipc.MethodResume, ipc.GateUnlock|ipc.GateAllowWhenKilled, nil)
	fd.start()
	r := fd.run(nil, "resume")
	if r.code != 0 || r.stdout != "The kill switch is not on. Nothing changed.\n" || r.stderr != "" || len(r.prompt.asked) != 0 {
		t.Fatalf("%d %q %q %q", r.code, r.stdout, r.stderr, r.prompt.asked)
	}
}

// Without the number the person cannot tell whose prompt it is: it goes away.
func TestPromptIsWithdrawnWhenTheNumberCannotBeShown(t *testing.T) {
	fd := newFakeDaemon(t)
	fd.withHello(nil, nil)
	fd.console.broken = io.ErrClosedPipe
	fd.reply(ipc.MethodApprovalCancel, ipc.GateAllowWhenKilled, nil)
	fd.reply(ipc.MethodResume, ipc.GateUnlock|ipc.GateAllowWhenKilled, nil)
	fd.start()
	r := fd.run(&fakePrompter{passwords: []string{"pw"}}, "resume")
	if r.code != 0 || r.stdout != "Kill switch is off. Traffic resumed.\n" || passwordsAsked(r.prompt) != 1 {
		t.Fatalf("%d %q %q %q", r.code, r.stdout, r.stderr, r.prompt.asked)
	}
	want := []string{ipc.MethodApprovalStart, ipc.MethodApprovalCancel, ipc.MethodAuthUnlock, ipc.MethodResume}
	if got := fd.methods(); !slices.Equal(got, want) || fd.params(ipc.MethodApprovalCancel) != `{"id":"A1"}` {
		t.Fatalf("calls %v", got)
	}
}

// What to do about it depends on what does not fit.
func TestTooLongSaysWhatDoesNotFit(t *testing.T) {
	for _, tc := range []struct {
		method string
		args   []string
		want   string
	}{
		{ipc.MethodAllowPathAdd, []string{"allow-path", abs("/x")}, "Windows Hello cannot show the path of this folder exactly as it is, so allowing it needs your Windows password. " +
			"With only a PIN, use a folder with a shorter path or without unusual characters.\n"},
		{ipc.MethodApprovalsDecide, []string{"approve", "T1"}, "Windows Hello cannot show all of this task exactly as it is, so approving it needs your Windows password. " +
			"cravv-connect approvals shows it in full. With only a PIN you cannot approve it on this PC yet.\n"},
	} {
		fd := newFakeDaemon(t)
		fd.withHello(approve.ErrNotExact, nil)
		fd.reply(tc.method, ipc.GateUnlock, nil)
		fd.start()
		if r := fd.run(&fakePrompter{passwords: []string{"pw"}}, tc.args...); fd.console.String() != tc.want {
			t.Errorf("%s: %d %q", tc.method, r.code, fd.console.String())
		}
	}
}
