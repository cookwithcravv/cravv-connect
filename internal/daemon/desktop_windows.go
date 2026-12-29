package daemon

import (
	"log/slog"

	"github.com/cookwithcravv/cravv-connect/internal/winrt"
)

// How Windows knows and names the sender of our notifications.
const (
	toastAppID   = "Cravv.Connect"
	toastAppName = "cravv-connect"
)

// NewDesktopNotifier returns the Windows notifier. Failures go to log.
func NewDesktopNotifier(log *slog.Logger) DesktopNotifier {
	return toastNotifier{show: winrt.Toast.Show, log: log}
}

type toastNotifier struct {
	show func(winrt.Toast) error
	log  *slog.Logger
}

// CarriesCodes is false: Windows keeps the text of notifications in a
// database that every process of this user can read, so an agent could read a
// code there and approve on its own.
func (toastNotifier) CarriesCodes() bool { return false }

// Notify shows the notification without blocking the caller. A person can
// miss a notification anyway, so a failure is only logged.
func (n toastNotifier) Notify(title, text string) {
	go func() {
		if err := n.show(winrt.Toast{AppID: toastAppID, AppName: toastAppName, Title: title, Text: text}); err != nil {
			n.log.Warn("could not show a desktop notification", "err", err)
		}
	}()
}
