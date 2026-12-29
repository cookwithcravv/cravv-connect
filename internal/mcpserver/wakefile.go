package mcpserver

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"

	"github.com/cookwithcravv/cravv-connect/internal/privfile"
	"github.com/cookwithcravv/cravv-connect/internal/shellarg"
)

// The wake token reaches the listener through a file only this user can
// read, named on the listener's command line. It is never put on a
// command line itself: Claude Code runs a Bash tool command as
// `zsh -c <command>`, so anything in the command text (a printf or echo
// builtin included) is visible in ps to every local user, and the command
// text is also stored in the chat transcript. The file lives in the
// state directory, both private, is written with O_EXCL and is removed
// when the session closes or this MCP server exits.

var errNoWakeDir = errors.New("no wake directory configured")

// WriteWakeFile writes token to a new private file and returns its path.
// A chat keeps at most one: an earlier file is removed.
func (s *Session) WriteWakeFile(token string) (string, error) {
	if s.wakeDir == "" {
		return "", errNoWakeDir
	}
	if err := privfile.MkdirAll(s.wakeDir); err != nil {
		return "", err
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	path := filepath.Join(s.wakeDir, "wake-"+hex.EncodeToString(b[:]))
	f, err := privfile.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return "", err
	}
	if _, err := f.WriteString(token + "\n"); err != nil {
		f.Close()
		os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return "", err
	}
	s.mu.Lock()
	old := s.wakeFile
	s.wakeFile = path
	s.mu.Unlock()
	if old != "" {
		os.Remove(old)
	}
	return path, nil
}

// RemoveWakeFile deletes the chat's wake file, if any.
func (s *Session) RemoveWakeFile() {
	s.mu.Lock()
	path := s.wakeFile
	s.wakeFile = ""
	s.mu.Unlock()
	if path != "" {
		os.Remove(path)
	}
}

// ListenerCommand is the background command that listens with wakeFile. ok
// is false when no command line works: on Windows the agent may run it in
// Git Bash or PowerShell, and some paths have no form that both accept.
func (s *Session) ListenerCommand(wakeFile string) (command string, ok bool) {
	prog := s.listenerProgram
	if prog == "" {
		prog = plainProgram
	}
	if s.goos != "windows" {
		return shellarg.POSIX(prog) + " listen --wake-file " + shellarg.POSIX(wakeFile), true
	}
	plain, ok := shellarg.WindowsProgram(prog)
	if !ok { // a user folder with a space, say, and not on the PATH yet
		return shellarg.ViaPowerShell(prog, "listen", "--wake-file", wakeFile)
	}
	file, ok := shellarg.BothWindowsShells(wakeFile)
	if !ok {
		return "", false
	}
	return plain + " listen --wake-file " + file, true
}

// NoListener reports whether this chat gets no listener command. A wake
// file's own name never matters: it is plain letters and digits.
func (s *Session) NoListener() bool {
	if s.wakeDir == "" {
		return false // the token goes to the listener's stdin
	}
	_, ok := s.ListenerCommand(filepath.Join(s.wakeDir, "wake-0"))
	return !ok
}
