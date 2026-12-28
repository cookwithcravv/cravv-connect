package daemon

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/approve"
	"github.com/cookwithcravv/cravv-connect/internal/auth"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/hello"
)

// exemptVerifier is a verifier like the Windows one, where every check is a
// logon on the real account.
type exemptVerifier struct{ d2CountingVerifier }

func (*exemptVerifier) SelfTestExempt() {}

var _ auth.SelfTestExempt = (*exemptVerifier)(nil)

func TestSelfTestSkippedForExemptVerifier(t *testing.T) {
	dir := t.TempDir()
	v := &exemptVerifier{}
	for _, service := range []string{"windows", "windows", "other"} { // new store, same store, changed service
		opts := d2Options(dir, &d2Relay{})
		opts.Verifier, opts.Config.PAMService = v, service
		d, err := New(opts)
		if err != nil {
			t.Fatal(err)
		}
		st, err := d.Status().Status(t.Context())
		d.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range st.Errors {
			if e != "" && e == d.authWarning {
				t.Errorf("status warns about the password check: %s", e)
			}
		}
	}
	if n := v.calls.Load(); n != 0 {
		t.Fatalf("starting the daemon checked a password %d times", n)
	}
}

func TestApprovalMethods(t *testing.T) {
	for _, c := range []struct {
		goos            string
		hello, password bool
		want            []string
	}{
		{"windows", true, true, []string{"hello", "password"}},
		{"windows", false, true, []string{"password"}},
		{"windows", true, false, []string{"hello"}},
		{"windows", false, false, []string{}},
		{"darwin", false, true, nil}, // as before: not mentioned
		{"linux", false, false, nil},
	} {
		if got := approvalMethods(c.goos, c.hello, c.password); !slices.Equal(got, c.want) || (got == nil) != (c.want == nil) {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

// openAsker keeps its prompt open until it is withdrawn.
type openAsker struct{}

func (openAsker) Available() bool { return true }
func (openAsker) Ask(ctx context.Context, _ string) error {
	<-ctx.Done()
	return hello.ErrCancelled
}

// Every kill withdraws the open prompt, also one while the switch is on.
func TestKillWithdrawsTheOpenPrompt(t *testing.T) {
	opts := d2Options(t.TempDir(), &d2Relay{})
	clock := core.NewFakeClock(d2Epoch)
	opts.Hello, opts.Clock = openAsker{}, clock
	d, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, when := range []string{"first kill", "kill while killed"} {
		clock.Advance(approve.WithdrawnGap)
		id, _, err := d.Approvals().Start(1, "resume", "x", func() error { t.Error("approved"); return nil })
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Kill().Kill(t.Context()); err != nil {
			t.Fatal(err)
		}
		// Well under the 2 minutes after which a prompt ends by itself.
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		err = d.Approvals().Wait(ctx, 1, id)
		cancel()
		if !errors.Is(err, approve.ErrKilled) {
			t.Fatalf("%s: Wait = %v", when, err)
		}
	}
}
