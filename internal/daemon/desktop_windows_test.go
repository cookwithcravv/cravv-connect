package daemon

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/cookwithcravv/cravv-connect/internal/winrt"
)

func TestWindowsNotifierNeverCarriesCodes(t *testing.T) {
	if DesktopAvailable(NewDesktopNotifier(slog.New(slog.DiscardHandler))) {
		t.Fatal("a confirmation code could be shown in a Windows notification")
	}
}

func TestWindowsNotifierLogsFailuresAndGoesOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log bytes.Buffer
		var got winrt.Toast
		n := toastNotifier{
			show: func(toast winrt.Toast) error { got = toast; return errors.New("turned off") },
			log:  slog.New(slog.NewTextHandler(&log, nil)),
		}
		n.Notify("cravv-connect", "link request 3 from laptop")
		synctest.Wait()
		if want := (winrt.Toast{AppID: "Cravv.Connect", AppName: "cravv-connect", Title: "cravv-connect", Text: "link request 3 from laptop"}); got != want {
			t.Errorf("toast %+v, want %+v", got, want)
		}
		if !strings.Contains(log.String(), "turned off") || strings.Contains(log.String(), "laptop") {
			t.Errorf("log %q", log.String())
		}
	})
}
