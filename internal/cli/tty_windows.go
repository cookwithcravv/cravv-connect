package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"

	"golang.org/x/sys/windows"
	"golang.org/x/term"
)

// ErrNoTerminal is returned when no console a person can see is available.
var ErrNoTerminal = errors.New("this command needs a person at a terminal: run it in PowerShell or Windows Terminal")

// openTTY opens the console directly, whatever stdin and stdout are.
//
// A console can exist without anyone seeing it: Git Bash's own window (mintty)
// and agents start programs with a hidden one, where a question would wait
// forever. The cases hiddenConsole recognises are an error. It goes by the
// standard streams only, so a hidden console that one of them is connected to
// is not caught.
func openTTY() (in, out *os.File, err error) {
	if hiddenConsole(os.Getenv("MSYSTEM") != "", isConsole(os.Stdin), isConsole(os.Stdout), isConsole(os.Stderr)) {
		return nil, nil, ErrNoTerminal
	}
	in, err = os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		return nil, nil, ErrNoTerminal
	}
	out, err = os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		in.Close()
		return nil, nil, ErrNoTerminal
	}
	return in, out, nil
}

// openConsole opens the console for writing, when a person is likely to see it.
func openConsole() (io.WriteCloser, error) {
	in, out, err := openTTY()
	if err != nil {
		return nil, err
	}
	in.Close()
	return out, nil
}

// hiddenConsole reports whether nobody is likely to see this process's
// console. In Git Bash (gitBash) stdin tells: its window gives programs a
// pipe, and `winpty` or another terminal gives them a console. Elsewhere one
// standard stream on a console is enough, so redirecting some still works.
func hiddenConsole(gitBash, stdin, stdout, stderr bool) bool {
	if gitBash {
		return !stdin
	}
	return !stdin && !stdout && !stderr
}

// readConsole runs read, which asks on in and out, and leaves the console's
// mode as it was, also after Ctrl+C. With lines, whole lines with echo are
// turned on first: without them Enter gives \r and a line never ends.
func readConsole(in, out *os.File, lines bool, read func() error) error {
	fd := int(in.Fd())
	old, err := term.GetState(fd)
	if err != nil {
		return err
	}
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	restore := func() { _ = term.Restore(fd, old) }
	if lines {
		if err := setLineMode(in); err != nil {
			return err
		}
	}
	exit := func() {
		fmt.Fprintln(out)
		os.Exit(int(windows.STATUS_CONTROL_C_EXIT)) // what Ctrl+C gives without a handler
	}
	return guardConsole(interrupts, restore, exit, read)
}

func setLineMode(in *os.File) error {
	h := windows.Handle(in.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		return err
	}
	return windows.SetConsoleMode(h, mode|windows.ENABLE_LINE_INPUT|windows.ENABLE_ECHO_INPUT|windows.ENABLE_PROCESSED_INPUT)
}

func isConsole(f *os.File) bool {
	var mode uint32
	return f != nil && windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}
