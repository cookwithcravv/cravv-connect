//go:build unix

package install

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLaunchd(t *testing.T) {
	home := t.TempDir()
	r := &fakeRunner{fail: map[string]bool{"launchctl print": true}} // not loaded
	l := &Launchd{Cfg: ServiceConfig{Home: home, CravvHome: home + "/.cravv-connect", LogPath: home + "/.cravv-connect/daemon.log"}, Run: r, UID: 501,
		Poll: time.Millisecond}
	if l.Installed() {
		t.Fatal("installed before install")
	}
	if err := l.Install(bg, "/opt/a&b/cravv-connect"); err != nil {
		t.Fatal(err)
	}
	plist, err := os.ReadFile(filepath.Join(home, "Library", "LaunchAgents", "dev.cravv.connect.plist"))
	if err != nil || !strings.Contains(string(plist), "<string>/opt/a&amp;b/cravv-connect</string>") ||
		!strings.Contains(string(plist), "<string>"+home+"/.cravv-connect</string>") {
		t.Fatalf("%v\n%s", err, plist)
	}
	plistPath := filepath.Join(home, "Library", "LaunchAgents", "dev.cravv.connect.plist")
	want := []string{
		"launchctl bootout gui/501/dev.cravv.connect",
		"launchctl print gui/501/dev.cravv.connect",
		"launchctl bootstrap gui/501 " + plistPath,
	}
	if !slices.Equal(r.cmds, want) {
		t.Fatalf("%v", r.cmds)
	}
	// Not loaded: Start bootstraps (never a kickstart of a job that is gone).
	r.cmds = nil
	if err := l.Start(bg); err != nil || !slices.Equal(r.cmds, []string{"launchctl print gui/501/dev.cravv.connect", "launchctl bootstrap gui/501 " + plistPath}) {
		t.Fatalf("start when unloaded: %v %v", err, r.cmds)
	}
	// Still loaded (the daemon exited on its own): Start kickstarts.
	r.cmds, r.fail = nil, nil
	if err := l.Start(bg); err != nil || !slices.Equal(r.cmds, []string{"launchctl print gui/501/dev.cravv.connect", "launchctl kickstart gui/501/dev.cravv.connect"}) {
		t.Fatalf("start when loaded: %v %v", err, r.cmds)
	}
	// Stop returns only once launchd has removed the job: bootout returns
	// before that, and a start in between would find the old job.
	r.cmds, r.failAfter = nil, map[string]int{"launchctl print": 3}
	if err := l.Stop(bg); err != nil {
		t.Fatal(err)
	}
	if want := []string{"launchctl bootout gui/501/dev.cravv.connect", "launchctl print gui/501/dev.cravv.connect",
		"launchctl print gui/501/dev.cravv.connect", "launchctl print gui/501/dev.cravv.connect",
		"launchctl print gui/501/dev.cravv.connect"}; !slices.Equal(r.cmds, want) {
		t.Fatalf("stop %v", r.cmds)
	}
	// A job launchd never unloads is an error, after the bound.
	l.UnloadWait = 20 * time.Millisecond
	r.cmds, r.failAfter = nil, nil
	if err := l.Stop(bg); err == nil || !strings.Contains(err.Error(), "did not unload") {
		t.Fatalf("stop that never unloads: %v", err)
	}
	// A job that is not loaded is already stopped.
	r.fail = map[string]bool{"launchctl bootout": true, "launchctl print": true}
	if err := l.Stop(bg); err != nil {
		t.Fatalf("stop when not loaded: %v", err)
	}
	if err := l.Uninstall(bg); err != nil || l.Installed() {
		t.Fatalf("uninstall %v", err)
	}
}

func TestSystemd(t *testing.T) {
	home := t.TempDir()
	r := &fakeRunner{}
	s := &Systemd{Cfg: ServiceConfig{Home: home, CravvHome: "/home/u/.cravv-connect", LogPath: "/home/u/.cravv-connect/daemon.log"}, Run: r}
	if err := s.Install(bg, "/usr/local/bin/cravv-connect"); err != nil {
		t.Fatal(err)
	}
	unit, _ := os.ReadFile(filepath.Join(home, ".config", "systemd", "user", "cravv-connect.service"))
	for _, line := range []string{"ExecStart=/usr/local/bin/cravv-connect daemon run --log-file /home/u/.cravv-connect/daemon.log", "Environment=CRAVV_HOME=/home/u/.cravv-connect", "WantedBy=default.target"} {
		if !strings.Contains(string(unit), line+"\n") {
			t.Fatalf("missing %q in\n%s", line, unit)
		}
	}
	if !slices.Equal(r.cmds, []string{"systemctl --user daemon-reload", "systemctl --user enable --now cravv-connect.service"}) {
		t.Fatalf("%v", r.cmds)
	}
	if !strings.Contains(s.Unit("/opt/my tools/cravv-connect"), `ExecStart="/opt/my tools/cravv-connect" daemon run --log-file`) {
		t.Fatal(s.Unit("/opt/my tools/cravv-connect"))
	}
	// A unit that crashed too often is refused by the start rate limit
	// until reset-failed; stop waits for the job itself.
	r.cmds, r.fail = nil, map[string]bool{"systemctl --user reset-failed": true}
	if err := s.Start(bg); err != nil || !slices.Equal(r.cmds, []string{"systemctl --user reset-failed cravv-connect.service", "systemctl --user start cravv-connect.service"}) {
		t.Fatalf("start %v %v", err, r.cmds)
	}
	r.cmds, r.fail = nil, nil
	if err := s.Stop(bg); err != nil || !slices.Equal(r.cmds, []string{"systemctl --user stop cravv-connect.service"}) {
		t.Fatalf("stop %v %v", err, r.cmds)
	}
	r.cmds = nil
	if err := s.Uninstall(bg); err != nil || s.Installed() {
		t.Fatal(err)
	}
	if !slices.Equal(r.cmds, []string{"systemctl --user disable --now cravv-connect.service", "systemctl --user daemon-reload"}) {
		t.Fatalf("%v", r.cmds)
	}
}

func TestLaunchdLogsToRotatingFile(t *testing.T) {
	home := t.TempDir()
	l := &Launchd{Cfg: ServiceConfig{Home: home, CravvHome: home + "/.c", LogPath: home + "/.c/daemon.log", StderrPath: home + "/.c/daemon-stderr.log"}}
	plist := l.Plist("/usr/local/bin/cravv-connect")
	for _, want := range []string{
		"<string>run</string>\n    <string>--log-file</string>\n    <string>" + home + "/.c/daemon.log</string>",
		"<key>StandardErrorPath</key>\n  <string>" + home + "/.c/daemon-stderr.log</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Fatalf("plist lacks %q:\n%s", want, plist)
		}
	}
	if strings.Contains(plist, "StandardOutPath") {
		t.Fatalf("stdout still appended to a file:\n%s", plist)
	}
}

func TestSystemdEscapesSpecifiersAndDollars(t *testing.T) {
	s := &Systemd{Cfg: ServiceConfig{CravvHome: "/home/u/100%$HOME", LogPath: "/home/u/100%$HOME/daemon.log"}}
	unit := s.Unit("/opt/50%off/$bin/cravv-connect")
	for _, want := range []string{
		"ExecStart=/opt/50%%off/$$bin/cravv-connect daemon run --log-file /home/u/100%%$$HOME/daemon.log\n",
		// Environment= expands specifiers but not variables: only % is doubled.
		"Environment=CRAVV_HOME=/home/u/100%%$HOME\n",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("unit lacks %q:\n%s", want, unit)
		}
	}
}
