package cli

import (
	"errors"
	"strings"

	"github.com/cookwithcravv/cravv-connect/internal/app"
	"github.com/cookwithcravv/cravv-connect/internal/auth"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

// friendlyErrors replaces daemon error text with advice for the human, keyed
// by wire kind. match narrows a kind that several daemon errors share to the
// one the advice is about; nil matches every error of the kind.
var friendlyErrors = []struct {
	kind  string
	match func(err error) bool
	msg   string
}{
	{
		kind:  app.KindAuthUnavailable,
		match: func(err error) bool { return strings.Contains(err.Error(), auth.ErrUnavailable.Error()) },
		msg:   "password check unavailable: this cravv-connect binary was built without PAM support; install a release build or rebuild with CGO_ENABLED=1",
	},
}

// otherRightsText is ipc.ErrOtherRights for people. install.ps1 looks for "the
// daemon is running with other rights" in it (scripts/install_ps1_test.go).
const otherRightsText = "the daemon is running with other rights than this window, so it refuses this command. " +
	"Run it in a normal PowerShell window, not as administrator (or in the kind of window that started the daemon)."

// foreignPipeText is ipc.ErrForeignPipe for people.
const foreignPipeText = "another user's program on this PC holds the name of cravv-connect's local connection, " +
	"so the daemon can be neither reached nor started. Nothing was sent to that program. " +
	"This is not normal: restart the PC, and check it for unwanted programs if it happens again."

// noAnswerText is ipc.ErrNoAnswer for people.
const noAnswerText = "the daemon's local connection exists, but nothing answers on it: the daemon is starting or hangs. " +
	"Try again in a few seconds. If that does not help, end cravv-connect.exe in Task Manager. " +
	"If it is not listed there, another program holds the connection's name: restart the PC."

// userMessage returns the text shown for err on stderr.
func userMessage(err error) string {
	if errors.Is(err, ipc.ErrOtherRights) {
		return otherRightsText
	}
	if errors.Is(err, ipc.ErrNoAnswer) {
		return noAnswerText
	}
	if errors.Is(err, ipc.ErrNoAccess) {
		return ipc.ErrNoAccess.Error() + ". Run this command in a normal terminal window."
	}
	if errors.Is(err, ipc.ErrForeignPipe) {
		return foreignPipeText
	}
	for _, f := range friendlyErrors {
		if ipc.IsKind(err, f.kind) && (f.match == nil || f.match(err)) {
			return f.msg
		}
	}
	return err.Error()
}
