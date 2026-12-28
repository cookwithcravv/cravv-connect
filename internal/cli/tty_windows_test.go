package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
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

const (
	envConsoleRole = "CRAVV_TEST_CONSOLE_ROLE" // owner or prompt
	usualMode      = windows.ENABLE_LINE_INPUT | windows.ENABLE_ECHO_INPUT | windows.ENABLE_PROCESSED_INPUT
)

// TestConsoleHelper is not a test: it is the processes of
// TestCtrlCAtPasswordPromptRestoresConsole.
func TestConsoleHelper(t *testing.T) {
	switch os.Getenv(envConsoleRole) {
	case "owner":
		consoleOwner(t)
	case "prompt":
		_, err := TTYPrompter{}.Password("Password: ")
		t.Fatalf("the prompt returned: %v", err)
	}
}

// consoleOwner has a console to itself, as a shell does. It starts the prompt
// there, sends Ctrl+C and looks at what is left of the console.
func consoleOwner(t *testing.T) {
	in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	h := windows.Handle(in.Fd())
	mode := func() (m uint32) {
		if err := windows.GetConsoleMode(h, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	// A line prompt works in a console something else left without line input,
	// and puts back what it found.
	broken := mode() &^ (windows.ENABLE_LINE_INPUT | windows.ENABLE_ECHO_INPUT)
	if err := windows.SetConsoleMode(h, broken); err != nil {
		t.Fatal(err)
	}
	if err := readConsole(in, os.Stdout, true, func() error {
		if m := mode(); m&usualMode != usualMode {
			t.Errorf("mode %#x during a line prompt", m)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if m := mode(); m != broken {
		t.Errorf("mode %#x after a line prompt, want %#x", m, broken)
	}

	before := broken | usualMode
	if err := windows.SetConsoleMode(h, before); err != nil {
		t.Fatal(err)
	}
	// Ctrl+C may be ignored here if whoever started the tests ignores it, and
	// children inherit that. Off again, then this process survives by a handler.
	setHandler := windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler")
	if ok, _, err := setHandler.Call(0, 0); ok == 0 {
		t.Fatal(err)
	}
	ignored := make(chan os.Signal, 1)
	signal.Notify(ignored, os.Interrupt)
	defer signal.Stop(ignored)

	cmd := exec.Command(os.Args[0], "-test.run=^TestConsoleHelper$")
	cmd.Env = append(os.Environ(), envConsoleRole+"=prompt", "MSYSTEM=")
	cmd.Stdin = in // a console, so the prompt is not refused as hidden
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	for deadline := time.Now().Add(20 * time.Second); mode()&windows.ENABLE_ECHO_INPUT != 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the password prompt never turned echo off")
		}
	}
	if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_C_EVENT, 0); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("Ctrl+C did not end the prompt")
	}
	if code := uint32(cmd.ProcessState.ExitCode()); code != uint32(windows.STATUS_CONTROL_C_EXIT) {
		t.Errorf("exit code %#x", code)
	}
	if m := mode(); m != before {
		t.Errorf("mode %#x after Ctrl+C, want %#x", m, before)
	}
}

// The console's mode outlives the process, so a Ctrl+C at the password prompt
// must not leave the person's shell without echo.
func TestCtrlCAtPasswordPromptRestoresConsole(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestConsoleHelper$")
	cmd.Env = append(os.Environ(), envConsoleRole+"=owner")
	cmd.WaitDelay = 5 * time.Second
	// A console of its own, so the Ctrl+C reaches nothing else.
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_CONSOLE}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// The number of a Windows Hello prompt goes to a console a person sees, or no
// prompt is started.
func TestOpenConsoleNeedsAPerson(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	oldIn, oldOut, oldErr := os.Stdin, os.Stdout, os.Stderr
	os.Stdin, os.Stdout, os.Stderr = r, w, w // as an agent starts a program
	defer func() { os.Stdin, os.Stdout, os.Stderr = oldIn, oldOut, oldErr }()
	t.Setenv("MSYSTEM", "")
	open := DefaultEnv().Console
	if open == nil {
		t.Fatal("no console on Windows")
	}
	if c, err := open(); !errors.Is(err, ErrNoTerminal) {
		t.Fatalf("opened %v, %v", c, err)
	}
}
