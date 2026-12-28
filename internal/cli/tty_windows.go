package cli

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// ErrNoTerminal is returned when no console a person can see is available.
var ErrNoTerminal = errors.New("this command needs a person at a terminal: run it in PowerShell or Windows Terminal")

// openTTY opens the console directly, whatever stdin and stdout are.
//
// A console can exist without anyone seeing it: Git Bash's own window (mintty)
// and agents start programs with a hidden one. A question there would wait
// forever, so those cases are an error.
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

func isConsole(f *os.File) bool {
	var mode uint32
	return f != nil && windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}
