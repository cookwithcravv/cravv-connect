package cli

import (
	"runtime"

	"github.com/cookwithcravv/cravv-connect/internal/config"
)

// signInService is what the Windows sign-in entry adds to ServiceManager. It
// only starts the daemon: unlike launchd and systemd it does not watch over
// the process, so its Stop does nothing.
type signInService interface {
	// CanStart returns why the daemon must not or cannot start from here,
	// with or without an entry.
	CanStart() error
	// CanInstall returns why installing the entry for bin and then starting
	// the daemon would fail. The rules are stricter with an entry, so this can
	// fail where CanStart does not. It changes nothing.
	CanInstall(bin string) error
	// TurnedOff reports whether the user turned the entry off in Windows.
	TurnedOff() bool
	// Problem returns why the entry cannot start the daemon; nil without one.
	Problem() error
}

func signIn(env *Env) (signInService, bool) {
	s, ok := env.Service.(signInService)
	return s, ok
}

// canStart returns why startDaemon would fail before it starts anything. Ask
// before stopping a daemon that is to be started again.
func canStart(env *Env, paths config.Paths) error {
	if _, err := config.LoadReady(paths); err != nil {
		return err
	}
	if s, ok := signIn(env); ok {
		return s.CanStart()
	}
	return nil
}

// canInstall returns why `daemon install` would not get the daemon running.
// Setup asks before it changes anything. Only Windows has such a check.
func canInstall(env *Env) error {
	s, ok := signIn(env)
	if !ok {
		return nil
	}
	bin, err := serviceBinary(env)
	if err != nil {
		return err
	}
	return s.CanInstall(bin)
}

// signInPromise says what happens at the next sign-in, as the end of a
// sentence about the daemon.
func signInPromise(env *Env) (promise string, on bool) {
	if s, ok := signIn(env); ok && s.TurnedOff() {
		return "it will not start when you sign in to Windows: cravv-connect is turned off in Task Manager under Startup apps. Turn it on there.", false
	}
	return "it will start when you sign in to Windows.", true
}

// onWindows picks the text for this system.
func onWindows(windows, other string) string {
	if runtime.GOOS == "windows" {
		return windows
	}
	return other
}
