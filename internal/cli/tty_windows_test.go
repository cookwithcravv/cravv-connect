package cli

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// Git Bash's window runs programs with pipes and a hidden console. A question
// there would never be seen, so it is an error at once instead of a wait.
func TestOpenTTYRefusesGitBashWithoutConsole(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old }()
	t.Setenv("MSYSTEM", "MINGW64")

	done := make(chan error, 1)
	go func() {
		_, err := TTYPrompter{}.Password("Password: ")
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrNoTerminal) || !strings.Contains(err.Error(), "PowerShell or Windows Terminal") ||
			strings.Contains(err.Error(), "/dev/tty") {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("still waiting after 1 second")
	}
}

func TestHiddenConsole(t *testing.T) {
	for _, c := range []struct {
		name                           string
		gitBash, stdin, stdout, stderr bool
		want                           bool
	}{
		{"Git Bash window", true, false, false, false, true},
		{"Git Bash window, output on a console", true, false, true, true, true},
		{"Git Bash in Windows Terminal or winpty", true, true, true, true, false},
		{"PowerShell", false, true, true, true, false},
		{"PowerShell with piped input", false, false, true, true, false},
		{"PowerShell with input and output redirected", false, false, false, true, false},
		{"started by an agent", false, false, false, false, true},
	} {
		if got := hiddenConsole(c.gitBash, c.stdin, c.stdout, c.stderr); got != c.want {
			t.Errorf("%s: hidden = %v, want %v", c.name, got, c.want)
		}
	}
}
