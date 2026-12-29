package install

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const winBin = `C:\Users\a\AppData\Local\cravv-connect\cravv-connect.exe`

func winClaude(home string, lookPath func(string) (string, error)) *Claude {
	return &Claude{Home: home, Run: &claudeCLI{home: home}, LookPath: lookPath, GOOS: "windows"}
}

func settingsFile(home string) string { return filepath.Join(home, ".claude", "settings.json") }

// The skill of macOS and Linux must not change without a new
// IntegrationVersion: setup rewrites every install whose skill differs.
func TestSkillTextPerOS(t *testing.T) {
	const want = "68cb747e6ca9ddad317d8bb7d762f49994ea203b5828cb1ffa82d387ccaef42d"
	for _, goos := range []string{"darwin", "linux"} {
		s := (&Claude{GOOS: goos}).skill()
		if got := fmt.Sprintf("%x", sha256.Sum256([]byte(s))); got != want || IntegrationVersion != 2 {
			t.Errorf("%s: skill %s at version %d; a changed skill needs a new IntegrationVersion and hash", goos, got, IntegrationVersion)
		}
	}
	win := (&Claude{GOOS: "windows"}).skill()
	if !strings.Contains(win, "with the Bash or PowerShell tool and run_in_background") || strings.Contains(win, "the Bash tool") {
		t.Errorf("windows skill:\n%s", win)
	}
	if strings.Contains(win, "code>") || strings.Contains(win, "guess a code") || !strings.Contains(win, "Windows Hello") {
		t.Errorf("the windows skill talks about codes:\n%s", win)
	}
}

func TestClaudeWindowsHooks(t *testing.T) {
	home := t.TempDir()
	path := settingsFile(home)
	os.MkdirAll(filepath.Dir(path), 0o700)
	// Our hook in other spellings, and hooks that are not ours.
	os.WriteFile(path, []byte(`{"hooks": {
	  "Stop": [
	    {"hooks": [{"type": "command", "command": "D:\\Old\\CRAVV-Connect.EXE", "args": ["hook"]}]},
	    {"hooks": [{"type": "command", "command": "'D:\\My Tools\\cravv-connect.exe' hook"}]},
	    {"hooks": [{"type": "command", "command": "C:\\x\\cravv-connect.exe", "args": ["status"]}]},
	    {"hooks": [{"type": "command", "command": "C:\\x\\audit.exe", "args": ["hook"]}]}
	  ]}}`), 0o600)
	c := winClaude(home, found)
	if err := c.Install(bg, winBin); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(path)
	if err := c.Install(bg, winBin); err != nil {
		t.Fatal(err)
	}
	if second, _ := os.ReadFile(path); string(first) != string(second) {
		t.Fatalf("not idempotent:\n%s\n---\n%s", first, second)
	}
	hooks := readJSON(t, path)["hooks"].(map[string]any)
	for ev, n := range map[string]int{"UserPromptSubmit": 1, "Stop": 3} {
		groups := hooks[ev].([]any)
		if len(groups) != n {
			t.Fatalf("%s: %d groups, want %d: %v", ev, len(groups), n, groups)
		}
		h, _ := json.Marshal(groups[n-1].(map[string]any)["hooks"])
		want, _ := json.Marshal([]any{map[string]any{"type": "command", "command": winBin, "args": []string{"hook"}, "timeout": claudeHookTimeout}})
		if string(h) != string(want) {
			t.Fatalf("%s hook %s, want %s", ev, h, want)
		}
	}
	if !c.Installed() || c.Outdated() {
		t.Fatalf("installed %v outdated %v", c.Installed(), c.Outdated())
	}
	if err := c.Uninstall(bg); err != nil {
		t.Fatal(err)
	}
	hooks = readJSON(t, path)["hooks"].(map[string]any)
	if len(hooks) != 1 || len(hooks["Stop"].([]any)) != 2 {
		t.Fatalf("after uninstall %v", hooks)
	}
}

func TestClaudeWindowsAllowRules(t *testing.T) {
	listen := func(bin string) []string {
		var out []string
		for _, r := range (&Claude{GOOS: "windows"}).allowRules(bin, false) {
			if strings.Contains(r, " listen") {
				out = append(out, r)
			}
		}
		return out
	}
	plain := []string{"Bash(cravv-connect listen:*)", "PowerShell(cravv-connect listen *)"}
	full := "C:/Users/a/AppData/Local/cravv-connect/cravv-connect.exe"
	if got, want := listen(winBin), append(slices.Clone(plain), "Bash("+full+" listen:*)", "PowerShell("+full+" listen *)"); !slices.Equal(got, want) {
		t.Errorf("rules %q, want %q", got, want)
	}
	// No listener command ever names a path that needs quotes.
	if got := listen(`C:\Users\Jo O'Brien\cravv-connect.exe`); !slices.Equal(got, plain) {
		t.Errorf("rules %q, want %q", got, plain)
	}
}

// Only the VS Code extension: there is no claude command, so everything
// but the MCP entry is installed and the error carries that entry.
func TestClaudeWindowsWithoutCLI(t *testing.T) {
	home := t.TempDir()
	c := winClaude(home, missing)
	err := c.Install(bg, winBin)
	var manual *ManualEntryError
	if !errors.As(err, &manual) || !errors.Is(err, ErrClaudeNotFound) {
		t.Fatalf("err %v", err)
	}
	if manual.File != `%USERPROFILE%\.claude.json` {
		t.Fatalf("file %q", manual.File)
	}
	want := `{
  "mcpServers": {
    "cravv-connect": {
      "type": "stdio",
      "command": "C:\\Users\\a\\AppData\\Local\\cravv-connect\\cravv-connect.exe",
      "args": [
        "mcp"
      ]
    }
  }
}`
	if manual.Entry != want || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), manual.File) {
		t.Fatalf("entry %s\nerror %v", manual.Entry, err)
	}
	if !c.hooksPresent() || !slices.Contains(allowList(t, settingsFile(home)), "PowerShell(cravv-connect listen *)") {
		t.Fatal("hooks or rules missing")
	}
	if b, _ := os.ReadFile(c.skillPath()); string(b) != c.skill() {
		t.Fatalf("skill %q", b)
	}
	if len(c.Run.(*claudeCLI).cmds) != 0 || c.Installed() {
		t.Fatalf("commands %v, installed %v", c.Run.(*claudeCLI).cmds, c.Installed())
	}

	// Once the user added the entry, there is nothing left to say, unless
	// it starts another binary.
	os.WriteFile(filepath.Join(home, ".claude.json"), []byte(manual.Entry), 0o600)
	if err := c.Install(bg, winBin); err != nil || !c.Installed() {
		t.Fatalf("entry added: %v, installed %v", err, c.Installed())
	}
	if err := c.Install(bg, `c:/users/A/appdata/local/cravv-connect/Cravv-Connect.exe`); err != nil {
		t.Fatalf("the same file in another spelling: %v", err)
	}
	if err := c.Install(bg, `D:\new\cravv-connect.exe`); !errors.As(err, &manual) {
		t.Fatalf("entry for another binary: %v", err)
	}

	c = winClaude(t.TempDir(), missing)
	c.ConfigDir = `D:\claude`
	if err := c.Install(bg, winBin); !errors.As(err, &manual) || manual.File != c.claudeUserConfig() {
		t.Fatalf("CLAUDE_CONFIG_DIR: %v", err)
	}
}

func TestClaudeWithoutCLIElsewhereChangesNothing(t *testing.T) {
	home := t.TempDir()
	c := &Claude{Home: home, Run: &fakeRunner{}, LookPath: missing, GOOS: "darwin"}
	err := c.Install(bg, bin)
	var manual *ManualEntryError
	if err != ErrClaudeNotFound || errors.As(err, &manual) ||
		err.Error() != "claude CLI not found on PATH; install Claude Code first, or see docs/agents.md for manual setup" {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(settingsFile(home)); !os.IsNotExist(err) {
		t.Fatal("settings written")
	}
}

func TestCodexWindowsPathSurvives(t *testing.T) {
	home := t.TempDir()
	c := &Codex{Home: home, LookPath: found}
	const path = `C:\Users\Jo O'Brien\new\tools\cravv-connect.exe`
	for range 2 {
		if err := c.Install(bg, path); err != nil {
			t.Fatal(err)
		}
	}
	lines, err := c.read()
	if err != nil || len(lines) != 3 {
		t.Fatalf("%q %v", lines, err)
	}
	// A TOML basic string with only \\ escapes is also a JSON string.
	var got string
	if err := json.Unmarshal([]byte(strings.TrimPrefix(lines[1], "command = ")), &got); err != nil || got != path {
		t.Fatalf("read back %q %v", got, err)
	}
}

// A hook that only mentions cravv-connect is the user's: install and
// uninstall must not delete it.
func TestIsOurHookOnWindows(t *testing.T) {
	c := &Claude{GOOS: "windows"}
	for cmd, want := range map[string]bool{
		`C:\b\cravv-connect.exe hook`:                        true,
		`C:/b/Cravv-Connect.EXE hook`:                        true,
		`cravv-connect hook`:                                 true,
		`"C:\my tools\cravv-connect.exe" hook`:               true,
		`'C:\Jo "x"\cravv-connect.exe' hook`:                 true,
		`C:\tools\log.exe C:\b\cravv-connect.exe hook`:       false,
		`echo hi >> C:/log.txt; C:/b/cravv-connect.exe hook`: false,
		`"C:\tools\log.exe" "C:\b\cravv-connect.exe" hook`:   false,
		`log.exe&&C:/b/cravv-connect.exe hook`:               false,
		`log.exe|C:/b/cravv-connect.exe hook`:                false,
		`$(log)/cravv-connect.exe hook`:                      false,
		`"C:/b/cravv-connect.exe hook`:                       false,
		`" hook`:                                             false,
		`C:\my tools\cravv-connect.exe hook`:                 false,
		`C:\b\cravv-connect-dev.exe hook`:                    false,
	} {
		if got := c.isOurHook(cmd, nil); got != want {
			t.Errorf("isOurHook(%q) = %v", cmd, got)
		}
	}
}

// npm installs claude as a .cmd script, and cmd.exe would split or expand
// some paths: those are never passed to it.
func TestClaudeWindowsCmdShim(t *testing.T) {
	at := func(p string) func(string) (string, error) {
		return func(string) (string, error) { return p, nil }
	}
	const cmdShim = `C:\npm\claude.CMD`
	for _, tc := range []struct {
		claude, bin string
		byHand      bool
	}{
		{cmdShim, `C:\Users\R&D\cravv-connect.exe`, true},
		{`C:\npm\claude.bat`, `C:\100%\cravv-connect.exe`, true},
		{cmdShim, `C:\a^b\cravv-connect.exe`, true},
		{cmdShim, `C:\a!b\cravv-connect.exe`, true},
		{cmdShim, winBin, false},
		{`C:\bin\claude.exe`, `C:\Users\R&D\cravv-connect.exe`, false},
	} {
		home := t.TempDir()
		c := winClaude(home, at(tc.claude))
		err := c.Install(bg, tc.bin)
		var manual *ManualEntryError
		if errors.As(err, &manual) != tc.byHand || (!tc.byHand && err != nil) {
			t.Fatalf("%+v: %v", tc, err)
		}
		cmds := c.Run.(*claudeCLI).cmds
		if (len(cmds) == 0) != tc.byHand || !c.hooksPresent() {
			t.Fatalf("%+v: commands %v", tc, cmds)
		}
		if !tc.byHand {
			continue
		}
		if errors.Is(err, ErrClaudeNotFound) || strings.Contains(err.Error(), "not on PATH") || !strings.Contains(err.Error(), ".cmd") {
			t.Fatalf("wrong reason: %v", err)
		}
		// Uninstall gives the script only fixed words, never a path.
		if err := c.Uninstall(bg); err != nil {
			t.Fatal(err)
		}
		if cmds := c.Run.(*claudeCLI).cmds; !slices.Equal(cmds, []string{"claude mcp remove --scope user cravv-connect"}) {
			t.Fatalf("uninstall commands %v", cmds)
		}
	}
}

// Without the claude command the MCP entry stays. Windows says so, and how to
// remove it: the VS Code extension keeps starting the server otherwise.
func TestClaudeUninstallLeavesTheEntry(t *testing.T) {
	entry := func(home string) {
		os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers": {"cravv-connect": {"command": "x"}}}`), 0o600)
	}
	installed := func(goos string) (*Claude, string) {
		home := t.TempDir()
		c := &Claude{Home: home, Run: &claudeCLI{home: home}, LookPath: found, GOOS: goos}
		if err := c.Install(bg, winBin); err != nil {
			t.Fatal(err)
		}
		return c, home
	}
	gone := func(c *Claude) {
		t.Helper()
		if _, err := os.Stat(c.skillPath()); c.hooksPresent() || err == nil {
			t.Error("the hooks or the skill are still there")
		}
	}

	c, _ := installed("windows")
	c.LookPath = missing
	err := c.Uninstall(bg)
	var left *EntryLeftError
	if !errors.As(err, &left) || err.Error() != `the claude command is not on PATH, so the MCP server entry is still there. `+
		`The hooks, the allow rules and the /cravv skill are removed. To remove the entry, delete the "cravv-connect" part of "mcpServers" in %USERPROFILE%\.claude.json` {
		t.Errorf("no claude command: %v", err)
	}
	gone(c)

	c, home := installed("windows")
	c.Run = &fakeRunner{fail: map[string]bool{"claude mcp remove": true}}
	if err := c.Uninstall(bg); !errors.As(err, &left) || !strings.HasPrefix(err.Error(), "the claude command failed, so ") {
		t.Errorf("a failing claude command: %v", err)
	}
	gone(c)
	os.Remove(filepath.Join(home, ".claude.json"))
	if err := c.Uninstall(bg); err != nil {
		t.Errorf("no entry: %v", err)
	}

	c, home = installed("windows")
	c.ConfigDir = home
	c.LookPath = missing
	if err := c.Uninstall(bg); err == nil || !strings.HasSuffix(err.Error(), " in "+filepath.Join(home, ".claude.json")) {
		t.Errorf("CLAUDE_CONFIG_DIR: %v", err)
	}

	// Nothing but the entry, added by hand.
	home = t.TempDir()
	entry(home)
	if err := winClaude(home, missing).Uninstall(bg); !errors.As(err, &left) {
		t.Errorf("only the entry: %v", err)
	}

	for _, goos := range []string{"darwin", "linux"} {
		c, _ := installed(goos)
		c.LookPath = missing
		if err := c.Uninstall(bg); err != nil || !c.mcpRegistered() {
			t.Errorf("%s: %v", goos, err)
		}
	}
}
