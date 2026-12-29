package mcpserver

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/ipc"
	"github.com/cookwithcravv/cravv-connect/internal/present"
)

// The texts agents get on macOS and Linux do not change with Windows support.
func TestListenerTextsPerOS(t *testing.T) {
	const want = "bb2d54c0a68d10fb6a8aadde3651f171b0ccde17eeef0f8a30f83a6c8ef441af"
	for _, goos := range []string{"darwin", "linux"} {
		if got := fmt.Sprintf("%x", sha256.Sum256([]byte(present.ForOS(ListenerNext, goos)))); got != want {
			t.Errorf("%s: ListenerNext changed: %s", goos, got)
		}
	}
	if s := present.ForOS(ListenerNext, "windows"); !strings.Contains(s, "the Bash or PowerShell tool with run_in_background") {
		t.Error(s)
	}
}

func TestListenerCommandPerOS(t *testing.T) {
	const wake = `C:\Users\Jo O'Brien\.cravv-connect\wake\wake-1`
	for _, tc := range []struct {
		goos, prog, wake, want string
	}{
		{"darwin", "/opt/my tools/cravv-connect", "/h/wake-1", "'/opt/my tools/cravv-connect' listen --wake-file /h/wake-1"},
		{"linux", "", "/h/wake-1", "cravv-connect listen --wake-file /h/wake-1"},
		{"windows", "cravv-connect", wake, `cravv-connect listen --wake-file "C:/Users/Jo O'Brien/.cravv-connect/wake/wake-1"`},
		{"windows", `C:\b\cravv-connect.exe`, `C:\h\wake-1`, "C:/b/cravv-connect.exe listen --wake-file C:/h/wake-1"},
		{"windows", `C:\my tools\cravv-connect.exe`, `C:\h\wake-1`,
			`powershell -NoProfile -NonInteractive -Command "& 'C:/my tools/cravv-connect.exe' 'listen' '--wake-file' 'C:/h/wake-1'"`},
		{"windows", `C:\Users\$a\cravv-connect.exe`, `C:\h\wake-1`, ""},
		{"windows", "cravv-connect", `C:\Users\$a\wake-1`, ""},
	} {
		s := &Session{goos: tc.goos, listenerProgram: tc.prog}
		if got, ok := s.ListenerCommand(tc.wake); got != tc.want || ok != (tc.want != "") {
			t.Errorf("%+v: %q %v", tc, got, ok)
		}
	}
}

func TestShareOnWindows(t *testing.T) {
	const reopen = "reopen VS Code or the terminal"
	const once = "allow it once, not always: a lasting rule for powershell would let you run anything"
	for _, tc := range []struct {
		name, prog  string
		command     bool
		wantsReopen bool
	}{
		{"on PATH", "cravv-connect", true, false},
		{"not on PATH", `C:\b\cravv-connect.exe`, true, true},
		{"a folder with a space", `C:\my tools\cravv-connect.exe`, true, true},
		{"no form for both shells", `C:\Users\$a\cravv-connect.exe`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDaemonFake(t)
			d.handle(ipc.MethodSessionShare, ipc.GateSession, func(*ipc.ConnState, json.RawMessage) (any, error) {
				return ipc.ShareResult{Session: ipc.SharedSessionView{Name: "lead", State: "open"}, WakeToken: "WAKE-SECRET", ReattachToken: "R"}, nil
			})
			d.start()
			dir := filepath.Join(t.TempDir(), "wake")
			cs, _ := connectWith(t, d, "claude-code", Options{WakeDir: dir, ListenerProgram: tc.prog, GOOS: "windows"}, nil, "")
			if got := cs.InitializeResult().Instructions; !strings.Contains(got, "the Bash or PowerShell tool") {
				t.Errorf("instructions %q", got)
			}
			text, isErr := callTool(t, cs, "session_share", map[string]any{"name": "lead"})
			var out map[string]any
			if err := json.Unmarshal([]byte(text), &out); err != nil || isErr || strings.Contains(text, "WAKE-SECRET") {
				t.Fatalf("%v %q", err, text)
			}
			next := out["next"].(string)
			if strings.Contains(next, reopen) != tc.wantsReopen {
				t.Errorf("next %q", next)
			}
			// Only the command that goes through powershell is asked about.
			if strings.Contains(next, once) != (tc.name == "a folder with a space") {
				t.Errorf("next %q", next)
			}
			listener, has := out["listener"]
			if has != tc.command {
				t.Fatalf("listener %v", listener)
			}
			files, _ := os.ReadDir(dir)
			if tc.command {
				if !strings.Contains(next, "the Bash or PowerShell tool") || len(files) != 1 {
					t.Errorf("next %q, wake files %v", next, files)
				}
				return
			}
			if !strings.Contains(next, "call wait_for_message") || strings.Contains(next, "run_in_background") || len(files) != 0 {
				t.Errorf("next %q, wake files %v", next, files)
			}
		})
	}
}
