package cli

import (
	"errors"
	neturl "net/url"
	"runtime"

	"golang.org/x/sys/windows"
)

// launchBrowser opens url, which must be the local web UI: ShellExecute would
// also run a program or open a file it is given.
func launchBrowser(url string) error {
	if err := checkLocalURL(url); err != nil {
		return err
	}
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	file, err := windows.UTF16PtrFromString(url)
	if err != nil {
		return err
	}
	// ShellExecute may hand over to a COM component, which needs COM set up
	// on the calling thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE) == nil {
		defer windows.CoUninitialize()
	}
	return windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
}

func checkLocalURL(url string) error {
	u, err := neturl.Parse(url)
	if err != nil || u.Scheme != "http" || !loopbackHost(u.Hostname()) {
		return errors.New("not a link to this machine's web UI")
	}
	return nil
}
