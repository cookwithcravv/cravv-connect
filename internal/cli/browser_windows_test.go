package cli

import "testing"

func TestLaunchBrowserTakesOnlyLocalLinks(t *testing.T) {
	for _, url := range []string{"http://127.0.0.1:4000/?t=x", "http://localhost:4000/", "http://[::1]:4000/"} {
		if err := checkLocalURL(url); err != nil {
			t.Errorf("%s: %v", url, err)
		}
	}
	// None of these is opened: launchBrowser itself must refuse.
	for _, url := range []string{
		"", `C:\Windows\System32\calc.exe`, "calc.exe", `\\server\share\x.exe`, "file:///C:/Windows/System32/calc.exe",
		"https://127.0.0.1/", "http://example.com/", "http://127.0.0.1@example.com/", `http:C:\x.exe`, "http://",
	} {
		if err := launchBrowser(url); err == nil {
			t.Errorf("%q was accepted", url)
		}
	}
}
