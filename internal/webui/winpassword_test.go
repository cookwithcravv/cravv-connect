package webui

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

const addPINLine = `<p class="muted">Windows Hello is not set up or not available here. To set it up, add a PIN in Windows under Settings, Accounts, Sign-in options. On some PCs only the password works.</p>`

// On Windows without Windows Hello, every page that asks for the password says
// once where to add a PIN. Nothing else has the line.
func TestPagesSayWhereToAddAPIN(t *testing.T) {
	killed := statusDaemon(t)
	killed.setKilled(true)
	for name, tc := range map[string]struct {
		fd   *fakeDaemon
		path string
		asks bool
	}{
		"status":        {statusDaemon(t), "/status", false},
		"status killed": {killed, "/status", true},
		"devices":       {devicesDaemon(t), "/devices", true},
		"approvals":     {approvalsDaemon(t), "/approvals", true},
		"sessions":      {sessionsDaemon(t), "/sessions", false},
		"a device's":    {sessionsDaemon(t), "/sessions?machine=gpu-box", true},
	} {
		for _, goos := range []string{"windows", "linux", "darwin"} {
			u := newUIOn(t, tc.fd, goos)
			b := u.open()
			page := b.get(tc.path).body
			if strings.Contains(page, `type="password"`) != tc.asks {
				t.Fatalf("%s: a password field: %v, want %v\n%s", name, !tc.asks, tc.asks, page)
			}
			want := 0
			if goos == "windows" && tc.asks {
				want = 1
			}
			if n := strings.Count(page, addPINLine); n != want || strings.Count(page, "PIN in Windows") != want {
				t.Errorf("%s, %s: the line is there %d times, want %d", goos, name, n, want)
			}
			u.hello.Store(true)
			if strings.Contains(b.get(tc.path).body, "PIN in Windows") {
				t.Errorf("%s, %s: the line is there with Windows Hello", goos, name)
			}
		}
	}
}

// The error texts of macOS and Linux are pinned word for word.
func TestErrorTextsPerSystem(t *testing.T) {
	kind := func(k string) error { return &ipc.RemoteError{Kind: k} }
	const busy = "Another Windows Hello prompt is open or was just closed. If a Windows Hello prompt is open now, cancel it. It is not yours. Then wait a few seconds and try again, or use your "
	for _, tc := range []struct {
		err             error
		others, windows string
	}{
		{core.ErrBadPassword, "Incorrect password.", "Incorrect password. After 2 wrong passwords in a row, no password is accepted for 30 minutes."},
		{core.ErrLocked, "Too many wrong passwords. Password actions are locked for 15 minutes.", "Too many wrong passwords. Password actions are locked for 30 minutes."},
		{core.ErrAuthRequired, "This needs your login password.", "This needs your Windows password."},
		{kind(ipc.KindHelloCancelled), "The Windows Hello prompt was not approved. Try again, or use your login password.", "The Windows Hello prompt was not approved. Try again, or use your Windows password."},
		{kind(ipc.KindHelloBusy), busy + "login password.", busy + "Windows password."},
		{kind(ipc.KindHelloBlocked), "Too many Windows Hello prompts were not approved. Use your login password, or try again in 15 minutes.", "Too many Windows Hello prompts were not approved. Use your Windows password, or try again in 15 minutes."},
		{kind(ipc.KindHelloUnavailable), "Windows Hello is not available. Use your login password.", "Windows Hello is not available. Use your Windows password."},
		{errors.New("x"), "x", "x"},
	} {
		for goos, want := range map[string]string{"windows": tc.windows, "darwin": tc.others, "linux": tc.others} {
			if got := message(goos, tc.err); got != want {
				t.Errorf("%s: %q, want %q", goos, got, want)
			}
		}
	}
}

func TestWrongPasswordOnAWindowsPage(t *testing.T) {
	b := newUIOn(t, devicesDaemon(t), "windows").open()
	wantContains(t, b.follow("/devices", "/devices/pair", url.Values{"password": {"nope"}}).body,
		"Incorrect password. After 2 wrong passwords in a row, no password is accepted for 30 minutes.")
}
