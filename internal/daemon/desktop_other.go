//go:build !windows

package daemon

import (
	"log/slog"
	"os/exec"
	"runtime"
)

// NewDesktopNotifier returns an osascript notifier on macOS and a no-op
// elsewhere. There is deliberately no Linux notifier: notify-send takes
// the text as arguments, and a notification may carry a confirmation code
// that must never appear on a command line (see osascriptNotifier).
func NewDesktopNotifier(*slog.Logger) DesktopNotifier {
	if runtime.GOOS == "darwin" {
		return newOsascriptNotifier(func(cmd *exec.Cmd) error { return cmd.Run() })
	}
	return nopDesktop{}
}
