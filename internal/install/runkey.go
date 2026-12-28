package install

import (
	"fmt"
	"strings"
	"unicode/utf16"
)

// Names in the Windows startup entry. The two programs are always in the same
// folder: the launcher starts only the cravv-connect.exe beside it.
const (
	runValueName    = "cravv-connect"
	programName     = "cravv-connect.exe"
	launcherName    = "cravv-connect-background.exe"
	maxStartupChars = 260 // the longest entry Microsoft documents
)

// startupCommand is the startup entry that runs launcher for the state folder
// home.
func startupCommand(launcher, home string) (string, error) {
	cmd := quoteArg(launcher) + " --home " + quoteArg(home)
	if n := len(utf16.Encode([]rune(cmd))); n > maxStartupChars {
		return "", fmt.Errorf("the startup entry would be %d characters and Windows allows %d; "+
			"use shorter folder names for cravv-connect or its state folder: %s", n, maxStartupChars, cmd)
	}
	return cmd, nil
}

// quoteArg quotes a path for a Windows command line. A path has no quotes in
// it, but a backslash at its end (D:\) would escape the closing one.
func quoteArg(path string) string {
	end := path[len(strings.TrimRight(path, `\`)):]
	return `"` + path + end + `"`
}

// launcherIn returns the program a startup entry runs.
func launcherIn(value string) (string, error) {
	rest, quoted := strings.CutPrefix(value, `"`)
	launcher, _, closed := strings.Cut(rest, `"`)
	if !quoted || !closed || launcher == "" {
		return "", fmt.Errorf("the startup entry is not one cravv-connect made (%q); run `cravv-connect daemon install` again", value)
	}
	return launcher, nil
}
