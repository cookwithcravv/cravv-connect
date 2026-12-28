//go:build unix

package cli

import (
	"errors"
	"io"
	"os"
)

// ErrNoTerminal is returned when no controlling terminal is available.
var ErrNoTerminal = errors.New("this command needs a person at a terminal (no /dev/tty)")

// openTTY opens the controlling terminal. in and out are the same file.
func openTTY() (in, out *os.File, err error) {
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, nil, ErrNoTerminal
	}
	return f, f, nil
}

// readConsole runs read. A terminal's mode needs no care here.
func readConsole(_, _ *os.File, _ bool, read func() error) error { return read() }

// openConsole is only for Windows Hello (see Env.Console).
var openConsole func() (io.WriteCloser, error)
