package pathguard

import "strings"

// The Windows naming rules, as plain string functions so that they are
// tested on every OS.

// isDeviceName reports whether Windows may take a file name for a device:
// CON, PRN, AUX, NUL, CONIN$, CONOUT$, COM0 to COM9 and LPT0 to LPT9 in any
// case, also with an extension (nul.txt), a stream or trailing spaces. The
// superscript digits ¹²³ count as digits there. Newer Windows versions
// treat fewer of these as devices; all are matched because the list differs
// between versions.
func isDeviceName(name string) bool {
	if i := strings.IndexAny(name, ".:"); i >= 0 {
		name = name[:i]
	}
	name = strings.ToUpper(strings.TrimRight(name, " "))
	switch name {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	port, ok := strings.CutPrefix(name, "COM")
	if !ok {
		port, ok = strings.CutPrefix(name, "LPT")
	}
	if !ok {
		return false
	}
	switch port {
	case "0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
		return true
	}
	return false
}

// windowsPathProblem says why a path must not reach the Windows file API,
// or returns "" for an ordinary path: X:\folder\file or a relative one,
// with either slash. Everything refused here would name something other
// than the file it seems to name (a device, a stream, another machine, a
// name Windows rewrites), and opening a network path would already send
// this user's credentials to that machine.
func windowsPathProblem(p string) string {
	p = strings.ReplaceAll(p, "/", `\`)
	if strings.HasPrefix(p, `\\`) {
		return "is a network or device path"
	}
	if strings.HasPrefix(p, `\`) {
		return "does not name a drive"
	}
	if len(p) >= 2 && p[1] == ':' {
		letter := p[0] | 0x20
		if letter < 'a' || letter > 'z' || len(p) < 3 || p[2] != '\\' {
			return "is relative to a drive's current folder"
		}
		p = p[3:]
	}
	if strings.Contains(p, ":") {
		return "names an alternate data stream"
	}
	for _, r := range p {
		if r < 0x20 || strings.ContainsRune(`<>"|?*`, r) {
			return "contains a character that Windows does not allow in names"
		}
	}
	for part := range strings.SplitSeq(p, `\`) {
		if part == "" || part == "." || part == ".." {
			continue
		}
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return "has a name ending in a dot or a space, which Windows drops"
		}
		if isDeviceName(part) {
			return "names a device"
		}
	}
	return ""
}
