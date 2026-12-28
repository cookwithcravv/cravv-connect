package pathguard

import "testing"

func TestIsDeviceName(t *testing.T) {
	for _, n := range []string{
		"CON", "con", "Prn", "AUX", "nul", "COM1", "com9", "LPT1", "lpt9", "COM0",
		"COM¹", "com²", "LPT³", "CONIN$", "conout$",
		"nul.txt", "con.tar.gz", "NUL .txt", "nul ", "CON.", "aux:stream",
	} {
		if !isDeviceName(n) {
			t.Errorf("isDeviceName(%q) = false", n)
		}
	}
	for _, n := range []string{"", "console", "com", "COM10", "comx", "nul_", "_con", "xnul", "a.con", "lpt", "COM⁴", "CONIN"} {
		if isDeviceName(n) {
			t.Errorf("isDeviceName(%q) = true", n)
		}
	}
}

func TestWindowsPathProblem(t *testing.T) {
	for _, p := range []string{
		`\\server\share\x`, `//server/share/x`, `\/server\share\x`,
		`\\?\C:\proj\x`, `\\.\C:`, `//?/C:/proj/x`, `\??\C:\proj\x`,
		`\proj\x`, `/etc/passwd`,
		`C:`, `C:file`, `C:..\x`, `1:\x`, `é:\x`,
		`notes.txt:hidden`, `C:\proj\notes.txt:hidden`, `C:\proj\notes.txt::$DATA`, `sub::$INDEX_ALLOCATION\x`,
		`C:\proj\NUL`, `con.txt`, `sub/aux/x.txt`, `C:/proj/COM¹`, `CONIN$`,
		`a.txt.`, `a.txt `, `id_rsa. .`, `C:\proj\sub.\x`, `C:\proj\sub \x`, `...\x`,
		"a\x00b", "a\nb", `a*.txt`, `a?`, `a<b`, `a>b`, `a"b`, `a|b`,
	} {
		if windowsPathProblem(p) == "" {
			t.Errorf("windowsPathProblem(%q) accepts it", p)
		}
	}
	for _, p := range []string{
		`C:\proj\a.txt`, `c:/PROJ/a.txt`, `C:\`, `sub\a.txt`, `./sub/../a.txt`, `..\datasets\x`, `.`,
		`C:\My Projects\héllo 日本.txt`, `C:\proj\\a.txt`, `C:\RUNNER~1\x`, `.env`,
	} {
		if why := windowsPathProblem(p); why != "" {
			t.Errorf("windowsPathProblem(%q) = %q, want accepted", p, why)
		}
	}
}
