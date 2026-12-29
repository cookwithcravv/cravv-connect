package scripts

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The README's quick start installs with the same one-liner install.sh
// documents, then uses setup and setup --join; it has no em dashes.
func TestReadmeQuickStart(t *testing.T) {
	script, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	oneLiner := regexp.MustCompile(`(?m)^#   (curl -fsSL \S+/scripts/install\.sh \| sh)$`).FindSubmatch(script)
	if oneLiner == nil {
		t.Fatal("install.sh documents no one-liner")
	}
	readme, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	quick := string(readme)
	for _, want := range []string{string(oneLiner[1]), "\ncravv-connect setup\n", "\ncravv-connect setup --join cravv-join:", "type `/cravv`"} {
		if !strings.Contains(quick, want) {
			t.Errorf("README lacks %q", want)
		}
	}
	if strings.Contains(quick, "\u2014") {
		t.Error("README has an em dash")
	}
}

// Windows has its own one-liner, and the README names it exactly as
// install.ps1 does, with the folder the uninstall steps delete.
func TestReadmeWindowsInstall(t *testing.T) {
	script, err := os.ReadFile("install.ps1")
	if err != nil {
		t.Fatal(err)
	}
	oneLiner := regexp.MustCompile(`(?m)^#   (irm \S+/scripts/install\.ps1 \| iex)\r?$`).FindSubmatch(script)
	if oneLiner == nil {
		t.Fatal("install.ps1 documents no one-liner")
	}
	readme, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, windows, ok := strings.Cut(strings.ReplaceAll(string(readme), "\r\n", "\n"), "\n## Windows\n")
	if !ok {
		t.Fatal("README has no Windows section")
	}
	windows, _, _ = strings.Cut(windows, "\n## ")
	for _, want := range []string{
		"\n" + string(oneLiner[1]) + "\n",
		"\ncravv-connect setup --join cravv-join:",
		"`/cravv`",
		"_windows_amd64.zip --repo cookwithcravv/cravv-connect",
		"\n   cravv-connect uninstall claude\n   cravv-connect daemon uninstall\n",
		`"$env:LOCALAPPDATA\Programs\cravv-connect"`,
		"docs/security.md#windows",
	} {
		if !strings.Contains(windows, want) {
			t.Errorf("README's Windows section lacks %q", want)
		}
	}
}
