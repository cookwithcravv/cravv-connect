package scripts

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// otherRightsPhrase tells a daemon that refuses this window from a broken
// program. install.ps1 looks for it in what cravv-connect says.
const otherRightsPhrase = "the daemon is running with other rights"

// What install.ps1 must be to run through iex in Windows PowerShell 5.1,
// checked on every system. install_windows_test.go runs the script.
func TestInstallPs1Shape(t *testing.T) {
	b, err := os.ReadFile("install.ps1")
	if err != nil {
		t.Fatal(err)
	}
	script := string(b)
	if want := "#   irm https://raw.githubusercontent.com/cookwithcravv/cravv-connect/main/scripts/install.ps1 | iex\n"; !strings.Contains(script, want) {
		t.Errorf("install.ps1 does not document %q", want)
	}
	for _, v := range []string{"CRAVV_VERSION", "CRAVV_REPO", "CRAVV_BASE_URL", "CRAVV_TEST_PATH_KEY", "LOCALAPPDATA"} {
		if !regexp.MustCompile(`(?m)^#   ` + v + ` `).MatchString(script) {
			t.Errorf("install.ps1 does not document %s", v)
		}
	}
	// 5.1 reads a file without a byte order mark in the PC's old code page.
	for i, c := range b {
		if c > 126 || (c < 32 && c != '\n' && c != '\r') {
			t.Fatalf("install.ps1 has byte %#x at offset %d: keep it ASCII, without tabs", c, i)
		}
	}
	var code []string
	for _, line := range strings.Split(strings.ReplaceAll(script, "\r\n", "\n"), "\n") {
		if l := strings.TrimSpace(line); l != "" && !strings.HasPrefix(l, "#") {
			code = append(code, line)
		}
	}
	// exit would close the person's window.
	if m := regexp.MustCompile(`(?i)\bexit\b.*`).FindString(strings.Join(code, "\n")); m != "" {
		t.Errorf("install.ps1 uses exit: %s", m)
	}
	// The script reads whether the daemon runs from `daemon status`.
	cli, err := os.ReadFile("../internal/cli/cmd_daemon.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(script, "Daemon is running") || !strings.Contains(string(cli), `"Daemon is running (relay %s).\n"`) {
		t.Error("install.ps1 and `cravv-connect daemon status` disagree on what a running daemon looks like")
	}
	// And from the CLI's error that a daemon runs which refuses this window.
	msgs, err := os.ReadFile("../internal/cli/errors.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(script, "'"+otherRightsPhrase+"'") || !strings.Contains(string(msgs), `otherRightsText = "`+otherRightsPhrase+" ") {
		t.Errorf("install.ps1 and cravv-connect do not both say %q", otherRightsPhrase)
	}
	// One block: no setting or function leaks into the person's session, and
	// half a script runs nothing.
	if code[0] != "& {" || code[len(code)-1] != "}" {
		t.Errorf("install.ps1 is not one & { } block: starts %q, ends %q", code[0], code[len(code)-1])
	}
}
