package auth

import (
	"crypto/rand"
	"errors"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/cookwithcravv/cravv-connect/internal/core"
)

type logonCall struct{ user, domain, password string }

// fakeLogon gives the token from open to every logon and records it.
func fakeLogon(calls *[]logonCall, open func() (windows.Token, error)) logonVerifier {
	return logonVerifier{logon: func(user, domain, password *uint16) (windows.Token, error) {
		*calls = append(*calls, logonCall{windows.UTF16PtrToString(user), windows.UTF16PtrToString(domain), windows.UTF16PtrToString(password)})
		return open()
	}}
}

// anonymousToken returns a token of the ANONYMOUS LOGON account (S-1-5-7),
// the one other account a test can get a token of without a password.
func anonymousToken() (windows.Token, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	impersonate := windows.NewLazySystemDLL("advapi32.dll").NewProc("ImpersonateAnonymousToken")
	if ok, _, err := impersonate.Call(uintptr(windows.CurrentThread())); int32(ok) == 0 {
		return 0, err
	}
	var token windows.Token
	err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &token)
	if rerr := windows.RevertToSelf(); rerr != nil {
		panic(rerr) // the thread would go on as another user
	}
	return token, err
}

func TestLogonRefusesEmptyPassword(t *testing.T) {
	var calls []logonCall
	v := fakeLogon(&calls, windows.OpenCurrentProcessToken)
	err := v.Verify(`PC\me`, "")
	if !errors.Is(err, core.ErrBadPassword) || !errors.Is(err, ErrEmptyPassword) {
		t.Fatalf("err = %v, want ErrEmptyPassword matching core.ErrBadPassword", err)
	}
	if len(calls) != 0 {
		t.Fatal("a logon was attempted")
	}
}

// Windows stops reading at a NUL: "right\x00x" must not pass as "right".
func TestLogonRefusesPasswordWithNUL(t *testing.T) {
	var calls []logonCall
	v := fakeLogon(&calls, windows.OpenCurrentProcessToken)
	if err := v.Verify(`PC\me`, "right\x00x"); !errors.Is(err, core.ErrBadPassword) {
		t.Fatalf("err = %v, want core.ErrBadPassword", err)
	}
	if len(calls) != 0 {
		t.Fatal("a logon was attempted")
	}
}

// The only real logon in the tests. The user does not exist, so no account
// collects a failure.
func TestLogonUnknownUserIsBadPassword(t *testing.T) {
	name := `.\cravv-none-` + rand.Text()[:8] // 20 characters at most
	if err := NewPAM("windows").Verify(name, rand.Text()); !errors.Is(err, core.ErrBadPassword) {
		t.Fatalf("err = %v, want core.ErrBadPassword", err)
	}
}

func TestLogonOwnAccountIsAccepted(t *testing.T) {
	var calls []logonCall
	v := fakeLogon(&calls, windows.OpenCurrentProcessToken)
	if err := v.Verify(`PC\me`, "pw"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0] != (logonCall{"me", "PC", "pw"}) {
		t.Fatalf("logon calls %+v", calls)
	}
}

// A logon that worked, but as someone else (Guest, for example).
func TestLogonOtherAccountIsRefused(t *testing.T) {
	tok, err := anonymousToken()
	if err != nil {
		t.Fatal(err)
	}
	u, err := tok.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if got := u.User.Sid.String(); got != "S-1-5-7" {
		t.Fatalf("the test token belongs to %s", got)
	}
	tok.Close()

	var calls []logonCall
	v := fakeLogon(&calls, anonymousToken)
	if err := v.Verify(`PC\me`, "pw"); !errors.Is(err, core.ErrBadPassword) {
		t.Fatalf("err = %v, want core.ErrBadPassword", err)
	}
}

// If the account cannot be read, the password is refused, and not counted as
// a wrong one.
func TestLogonWithUnreadableTokenIsRefused(t *testing.T) {
	var calls []logonCall
	v := fakeLogon(&calls, func() (windows.Token, error) { return 0, nil })
	if err := v.Verify(`PC\me`, "pw"); err == nil || errors.Is(err, core.ErrBadPassword) {
		t.Fatalf("err = %v, want an error that is not core.ErrBadPassword", err)
	}
}

func TestLogonErrors(t *testing.T) {
	cases := []struct {
		code syscall.Errno
		want error // nil: neither a bad password nor a rejected account
	}{
		{windows.ERROR_LOGON_FAILURE, core.ErrBadPassword},
		{windows.ERROR_ACCOUNT_DISABLED, ErrAccountRejected},
		{windows.ERROR_ACCOUNT_EXPIRED, ErrAccountRejected},
		{windows.ERROR_PASSWORD_EXPIRED, ErrAccountRejected},
		{windows.ERROR_PASSWORD_MUST_CHANGE, ErrAccountRejected},
		{windows.ERROR_ACCOUNT_LOCKED_OUT, ErrAccountRejected},
		{windows.ERROR_ACCOUNT_RESTRICTION, ErrAccountRejected},
		{windows.ERROR_LOGON_TYPE_NOT_GRANTED, nil},
		{windows.ERROR_NO_LOGON_SERVERS, nil},
	}
	for _, c := range cases {
		var calls []logonCall
		err := fakeLogon(&calls, func() (windows.Token, error) { return 0, c.code }).Verify("me", "pw")
		for _, kind := range []error{core.ErrBadPassword, ErrAccountRejected} {
			if got, want := errors.Is(err, kind), c.want == kind; got != want {
				t.Errorf("code %d: %v; matches %q: %v, want %v", c.code, err, kind, got, want)
			}
		}
		if c.want != core.ErrBadPassword && !errors.Is(err, c.code) {
			t.Errorf("code %d is not kept in %v", c.code, err)
		}
	}
}

func TestSplitAccount(t *testing.T) {
	for _, c := range [][3]string{
		{`PC\me`, "me", "PC"},
		{`AzureAD\Ada Lovelace`, "Ada Lovelace", "AzureAD"},
		{"me@example.com", "me@example.com", ""},
		{"me", "me", "."},
	} {
		if u, d := splitAccount(c[0]); u != c[1] || d != c[2] {
			t.Errorf("splitAccount(%q) = %q, %q", c[0], u, d)
		}
	}
}

func TestLogonVerifierSkipsTheSelfTest(t *testing.T) {
	if _, ok := DefaultVerifier().(SelfTestExempt); !ok {
		t.Fatal("the Windows verifier is not SelfTestExempt")
	}
}

// The daemon runs for weeks: a handle left open per check would add up.
func TestLogonClosesHandles(t *testing.T) {
	handles := func() uint32 {
		var n uint32
		p := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessHandleCount")
		if ok, _, err := p.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&n))); int32(ok) == 0 {
			t.Fatal(err)
		}
		return n
	}
	var calls []logonCall
	v := fakeLogon(&calls, windows.OpenCurrentProcessToken)
	before := handles()
	const checks = 500
	for range checks {
		if err := v.Verify(`PC\me`, "pw"); err != nil {
			t.Fatal(err)
		}
	}
	if after := handles(); after > before+checks/2 {
		t.Fatalf("%d handles before %d checks, %d after", before, checks, after)
	}
}
