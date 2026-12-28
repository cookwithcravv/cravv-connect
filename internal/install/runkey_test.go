package install

import (
	"strings"
	"testing"
)

func TestStartupCommand(t *testing.T) {
	for _, c := range []struct{ launcher, home, want string }{
		{`C:\Users\me\AppData\Local\Programs\cravv-connect\cravv-connect-background.exe`, `C:\Users\me\.cravv-connect`,
			`"C:\Users\me\AppData\Local\Programs\cravv-connect\cravv-connect-background.exe" --home "C:\Users\me\.cravv-connect"`},
		{`C:\Users\José Ünal\my apps\cravv-connect-background.exe`, `C:\Users\José Ünal\日本 state`,
			`"C:\Users\José Ünal\my apps\cravv-connect-background.exe" --home "C:\Users\José Ünal\日本 state"`},
		// A backslash before the closing quote would escape it.
		{`D:\cravv-connect-background.exe`, `D:\`, `"D:\cravv-connect-background.exe" --home "D:\\"`},
	} {
		got, err := startupCommand(c.launcher, c.home)
		if err != nil || got != c.want {
			t.Errorf("startupCommand = %s, %v, want %s", got, err, c.want)
		}
		if l, h, ok := parseStartup(got); !ok || l != c.launcher || h != c.home {
			t.Errorf("parseStartup(%s) = %s, %s, %v", got, l, h, ok)
		}
	}
}

// Microsoft documents 260 characters as the limit of a startup entry.
func TestStartupCommandTooLong(t *testing.T) {
	fixed := len(`"C:\x.exe" --home "C:\"`)
	if got, err := startupCommand(`C:\x.exe`, `C:\`+strings.Repeat("é", 260-fixed)); err != nil {
		t.Fatalf("260 characters refused: %v (%s)", err, got)
	}
	if _, err := startupCommand(`C:\x.exe`, `C:\`+strings.Repeat("é", 261-fixed)); err == nil || !strings.Contains(err.Error(), "260") {
		t.Fatalf("261 characters: %v", err)
	}
}

func TestParseStartupRefusesOtherValues(t *testing.T) {
	for _, v := range []string{"", `""`, `C:\x.exe --home C:\y`, `"C:\x.exe`, `"C:\x.exe"`, `"C:\x.exe" --home C:\y`,
		`"C:\x.exe" --home "C:\y`, `"C:\x.exe" --home "`, `"C:\x.exe" --home ""`, `"" --home "C:\y"`, `"C:\x.exe" --home "C:\y" --more "z"`} {
		if l, h, ok := parseStartup(v); ok {
			t.Errorf("parseStartup(%q) = %q, %q", v, l, h)
		}
	}
}
