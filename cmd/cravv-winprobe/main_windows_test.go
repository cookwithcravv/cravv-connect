package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"os/user"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/cookwithcravv/cravv-connect/internal/auth"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/hello"
	"github.com/cookwithcravv/cravv-connect/internal/winrt"
)

// Errors that hold a path would give the user name away.
func TestDescribeNeverQuotesPaths(t *testing.T) {
	for want, err := range map[string]error{
		"Windows error 5":    &fs.PathError{Op: "fork/exec", Path: `C:\Users\ada\probe.exe`, Err: windows.ERROR_ACCESS_DENIED},
		"unknown error":      &exec.Error{Name: `C:\Users\ada\probe.exe`, Err: errors.New("ada")},
		"HRESULT 0x80004002": fmt.Errorf("ada: %w", winrt.HResult(0x80004002)),
		"timed out":          fmt.Errorf("ada: %w", context.DeadlineExceeded),
	} {
		if got := describe(err); got != want {
			t.Errorf("describe(%v) = %q, want %q", err, got, want)
		}
	}
}

func TestResultTexts(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{passwordResult(nil), "accepted"},
		{passwordResult(core.ErrBadPassword), "refused as wrong"},
		{passwordResult(fmt.Errorf("%w: %w", auth.ErrAccountRejected, windows.ERROR_ACCOUNT_DISABLED)), "account not allowed to sign in (Windows error 1331)"},
		{passwordResult(errors.New("ada")), "could not be checked (unknown error)"},
		{helloResult(nil, 1500*time.Millisecond), "approved after 1.5 seconds"},
		{helloResult(fmt.Errorf("%w: %w", hello.ErrCancelled, context.DeadlineExceeded), 2*time.Minute), "no answer after 120.0 seconds"},
		{helloResult(errors.New("ada"), 0), "failed (unknown error)"},
		{describe(winrt.NotificationsOffError(2)), "notifications are turned off (NotificationSetting 2)"},
		{foregroundOwner(false, false), "another program"},
		{foregroundOwner(false, true), "the probe's own window"},
		{foregroundOwner(true, false), "the background copy itself"},
		{accountKind("S-1-12-1-1-2-3-4", false, false), "Entra"},
		{accountKind("S-1-5-21-1-2-3-1001", true, true), "Microsoft"},
		{accountKind("S-1-5-21-1-2-3-1001", true, false), "local"},
		{accountKind("S-1-5-21-1-2-3-1001", false, false), "domain"},
		{accountKind("S-1-5-18", false, false), "other"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
	if got := helloResult(hello.ErrUnavailable, 0); !strings.HasPrefix(got, unavailablePrefix) {
		t.Errorf("unavailable: %q", got)
	}
}

// Reads this machine's facts, with no prompt, logon or notification.
func TestSystemFactsHoldNoName(t *testing.T) {
	r := results{windows: windowsVersion(), arch: architecture(), account: accountType()}
	t.Logf("\n%s", r.block())
	if strings.HasPrefix(r.account, "unknown") {
		t.Errorf("account type %q", r.account)
	}
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	_, name, _ := strings.Cut(u.Username, `\`)
	if strings.Contains(r.block(), name) {
		t.Error("the block holds the user name")
	}
}
