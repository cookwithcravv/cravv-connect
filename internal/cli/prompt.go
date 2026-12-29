package cli

import (
	"bufio"
	"fmt"
	"strings"

	"golang.org/x/term"
)

// Prompter asks the person at the terminal. Passwords are only ever read here,
// never from argv or the environment.
type Prompter interface {
	// Password reads a line without echo.
	Password(prompt string) (string, error)
	// Line reads a line; an empty answer returns def.
	Line(prompt, def string) (string, error)
}

// TTYPrompter talks to the terminal itself (openTTY), so piped
// stdin or stdout (for example an agent running the CLI) can never supply the
// password.
type TTYPrompter struct{}

func (TTYPrompter) Password(prompt string) (string, error) {
	in, out, err := openTTY()
	if err != nil {
		return "", err
	}
	defer in.Close()
	defer out.Close()
	fmt.Fprint(out, prompt)
	var b []byte
	err = readConsole(in, out, false, func() (err error) {
		b, err = term.ReadPassword(int(in.Fd()))
		return err
	})
	fmt.Fprintln(out)
	if err != nil {
		return "", ErrNoTerminal
	}
	return string(b), nil
}

func (TTYPrompter) Line(prompt, def string) (string, error) {
	in, out, err := openTTY()
	if err != nil {
		return "", err
	}
	defer in.Close()
	defer out.Close()
	if def != "" {
		fmt.Fprintf(out, "%s [%s]: ", prompt, def)
	} else {
		fmt.Fprintf(out, "%s: ", prompt)
	}
	var line string
	err = readConsole(in, out, true, func() (err error) {
		line, err = bufio.NewReader(in).ReadString('\n')
		return err
	})
	if err != nil && line == "" {
		return "", ErrNoTerminal
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return def, nil
	}
	return line, nil
}
