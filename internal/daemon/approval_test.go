package daemon

import (
	"slices"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/auth"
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
