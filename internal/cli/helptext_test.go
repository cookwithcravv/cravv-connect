package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

// What asks for the password elsewhere asks for Windows Hello first on Windows.
// The texts of macOS and Linux are pinned word for word.
func TestHelpSaysWhatIsAskedPerSystem(t *testing.T) {
	const elsewhere, windows = "asks for your password", "asks for Windows Hello or your password"
	want := map[string]string{ // command -> text on macOS and Linux
		"pair":        "Create a one-time join code for another machine (asks for your password)",
		"join":        "Join another machine using its join code or bind code (asks for your password)",
		"resume":      "Turn the kill switch off (asks for your password)",
		"allow-path":  "Let agents send files from an extra folder (asks for your password)",
		"link accept": "Accept a link request (asks for your password)",
		"link permit": "Set what the other side of a link may do here (raising asks for your password)",
		"approvals":   "Review tasks waiting for your approval (asks for your password once)",
		"approve":     "Approve one pending task (asks for your password)",
		"deny":        "Deny one pending task (asks for your password)",
	}
	for _, goos := range []string{"darwin", "linux", "windows"} {
		fd := newFakeDaemon(t)
		fd.goos = goos
		env, _, _ := fd.env(&fakePrompter{}, "")
		root := NewRoot(env)
		for name, text := range want {
			cmd, _, err := root.Find(strings.Fields(name))
			if err != nil {
				t.Fatal(err)
			}
			if goos == "windows" {
				// Each task gets a prompt of its own there.
				text = strings.Replace(strings.Replace(text, elsewhere, windows, 1), " once)", ")", 1)
			}
			if cmd.Short != text {
				t.Errorf("%s, %s: %q", goos, name, cmd.Short)
			}
		}

		says := elsewhere
		if goos == "windows" {
			says = windows
		}
		fd.reply(ipc.MethodKill, ipc.GateAllowWhenKilled, nil)
		fd.handle(ipc.MethodLinkRestrict, ipc.GateNone, func(*ipc.ConnState, json.RawMessage) (any, error) { return nil, core.ErrAuthRequired })
		fd.start()
		if r := fd.run(nil, "kill"); !strings.HasSuffix(r.stdout, "Run `cravv-connect resume` to turn it off ("+says+").\n") {
			t.Errorf("%s, kill: %q", goos, r.stdout)
		}
		if r := fd.run(nil, "link", "restrict", "2", "tasks-ask"); !strings.HasSuffix(r.stderr, "run cravv-connect link permit 2 tasks-ask ("+says+")\n") {
			t.Errorf("%s, link restrict: %q", goos, r.stderr)
		}
	}
}
