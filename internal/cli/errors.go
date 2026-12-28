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

// userMessage returns the text shown for err on stderr.
func userMessage(err error) string {
	if errors.Is(err, ipc.ErrOtherRights) {
		return otherRightsText
	}
	for _, f := range friendlyErrors {
		if ipc.IsKind(err, f.kind) && (f.match == nil || f.match(err)) {
			return f.msg
		}
	}
	return err.Error()
}
