// Package shellarg writes paths into the command lines cravv-connect hands
// to coding agents and their hooks.
package shellarg

import (
	"strings"
	"unicode"
)

// POSIX quotes s for a POSIX shell when needed.
func POSIX(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"\\$`!*?[]{}()<>|&;#~") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// BothWindowsShells writes the Windows path s so that Git Bash and
// PowerShell read it the same way: Claude Code runs commands in either. It
// uses forward slashes, which Windows accepts, and double quotes when
// needed. ok is false when no form works in both: inside double quotes both
// shells expand $ and the backtick, and PowerShell also ends the string at
// a curly double quote.
func BothWindowsShells(s string) (arg string, ok bool) {
	s = strings.ReplaceAll(s, `\`, "/")
	// \\?\ paths do not work with forward slashes, and Git Bash rewrites
	// some arguments that start with two of them.
	if s == "" || strings.HasPrefix(s, "//") ||
		strings.ContainsAny(s, "$`\"\u201c\u201d\u201e") || strings.ContainsFunc(s, unicode.IsControl) {
		return "", false
	}
	if strings.HasPrefix(s, "~") || strings.ContainsFunc(s, needsWindowsQuotes) {
		return `"` + s + `"`, true
	}
	return s, true
}

// needsWindowsQuotes lists what is plain in both shells rather than what is
// special. A tilde is special only at the start; short names (RUNNER~1)
// have it later.
func needsWindowsQuotes(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(":/._-+~", r)
}

// WindowsProgram is BothWindowsShells for the program of a command line. A
// program that needs quotes has no form: PowerShell runs a quoted path only
// after &, which Bash does not accept. ViaPowerShell is for those.
func WindowsProgram(s string) (prog string, ok bool) {
	prog, ok = BothWindowsShells(s)
	if !ok || strings.HasPrefix(prog, `"`) {
		return "", false
	}
	return prog, true
}

// ViaPowerShell runs prog, whose path needs quotes, with args in a way that
// Git Bash and PowerShell both accept: they start another PowerShell, which
// knows how to run a quoted path. ok is false when a path has no form.
func ViaPowerShell(prog string, args ...string) (command string, ok bool) {
	script := "&"
	for _, a := range append([]string{prog}, args...) {
		if _, ok := BothWindowsShells(a); !ok {
			return "", false
		}
		script += " '" + singleQuotes.Replace(strings.ReplaceAll(a, `\`, "/")) + "'"
	}
	return `powershell -NoProfile -NonInteractive -Command "` + script + `"`, true
}

// singleQuotes doubles everything PowerShell takes for a single quote, which
// is how it writes one inside a single-quoted string.
var singleQuotes = strings.NewReplacer("'", "''", "\u2018", "\u2018\u2018", "\u2019", "\u2019\u2019",
	"\u201a", "\u201a\u201a", "\u201b", "\u201b\u201b")
