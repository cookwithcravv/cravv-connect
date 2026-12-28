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
// after &, which Bash does not accept.
func WindowsProgram(s string) (prog string, ok bool) {
	prog, ok = BothWindowsShells(s)
	if !ok || strings.HasPrefix(prog, `"`) {
		return "", false
	}
	return prog, true
}
