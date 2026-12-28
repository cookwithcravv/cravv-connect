package shellarg

import "testing"

func TestPOSIX(t *testing.T) {
	for in, want := range map[string]string{
		"/usr/local/bin/cravv-connect": "/usr/local/bin/cravv-connect",
		"/opt/my tools/cravv-connect":  "'/opt/my tools/cravv-connect'",
		"/home/o'brien/x":              `'/home/o'\''brien/x'`,
		`C:\a`:                         `'C:\a'`,
		"":                             "''",
	} {
		if got := POSIX(in); got != want {
			t.Errorf("POSIX(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBothWindowsShells(t *testing.T) {
	for in, want := range map[string]string{
		`C:\Users\a\w`:            "C:/Users/a/w",
		`C:\Users\Jo O'Brien\w`:   `"C:/Users/Jo O'Brien/w"`,
		`C:\Users\RUNNER~1\w`:     "C:/Users/RUNNER~1/w",
		`C:\Users\José\w`:         "C:/Users/José/w",
		`C:\Users\a&b\w`:          `"C:/Users/a&b/w"`,
		`C:\Users\a,b;c(d)#e@f\w`: `"C:/Users/a,b;c(d)#e@f/w"`,
		"C:\\Users\\O\u2019B\\w":  "\"C:/Users/O\u2019B/w\"", // PowerShell takes it for a single quote
		"C:\\Users\\a\u00a0b\\w":  "\"C:/Users/a\u00a0b/w\"",
		`~\w`:                     `"~/w"`,
		`cravv-connect`:           "cravv-connect",
	} {
		if got, ok := BothWindowsShells(in); !ok || got != want {
			t.Errorf("BothWindowsShells(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{
		`C:\Users\$a\w`, "C:\\Users\\a`b\\w", `C:\Users\a"b\w`,
		"C:\\Users\\a\u201cb\\w", "C:\\Users\\a\u201db\\w", "C:\\Users\\a\u201eb\\w",
		"C:\\a\nb", "", `\\server\share\w`, `\\?\C:\w`,
	} {
		if got, ok := BothWindowsShells(in); ok || got != "" {
			t.Errorf("BothWindowsShells(%q) = %q %v, want no form", in, got, ok)
		}
	}
}

// PowerShell prints a quoted program path instead of running it, so a
// program has a form only when it needs no quotes.
func TestWindowsProgram(t *testing.T) {
	if got, ok := WindowsProgram(`C:\Users\a\cravv-connect.exe`); !ok || got != "C:/Users/a/cravv-connect.exe" {
		t.Errorf("%q %v", got, ok)
	}
	for _, in := range []string{`C:\Users\Jo O'Brien\cravv-connect.exe`, `C:\Users\$a\cravv-connect.exe`} {
		if got, ok := WindowsProgram(in); ok || got != "" {
			t.Errorf("WindowsProgram(%q) = %q %v, want no form", in, got, ok)
		}
	}
}

func TestViaPowerShell(t *testing.T) {
	const want = `powershell -NoProfile -NonInteractive -Command "& 'C:/Users/Jo O''Brien/cravv-connect.exe' 'listen' 'C:/a b/w'"`
	if got, ok := ViaPowerShell(`C:\Users\Jo O'Brien\cravv-connect.exe`, "listen", `C:\a b\w`); !ok || got != want {
		t.Errorf("%q %v, want %q", got, ok, want)
	}
	for _, args := range [][]string{{`C:\$a\x.exe`}, {`C:\a b\x.exe`, "C:\\a`b"}, {`\\server\my share\x.exe`}} {
		if got, ok := ViaPowerShell(args[0], args[1:]...); ok || got != "" {
			t.Errorf("ViaPowerShell(%q) = %q %v, want no form", args, got, ok)
		}
	}
}
