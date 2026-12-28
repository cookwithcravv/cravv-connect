package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/cookwithcravv/cravv-connect/internal/detach"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// startupKey lists what Windows starts when this user signs in. It needs no
// admin rights, and the programs run in the user's desktop session, which the
// Windows Hello prompt requires.
const startupKey = `Software\Microsoft\Windows\CurrentVersion\Run`

// approvedKey is where Windows keeps which of those entries the user turned
// off (Task Manager, Settings).
const approvedKey = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`

// RunKey starts the daemon at sign-in through a value under Key. Windows does
// not start it again after a crash.
type RunKey struct {
	Cfg ServiceConfig
	Key string // under HKEY_CURRENT_USER
	// ApprovedKey is only read, never written: turning the entry off is the
	// user's choice.
	ApprovedKey string
	// OwnHome is set when CRAVV_HOME names the state folder, as tests and
	// separate daemons do.
	OwnHome bool
	// Launch starts the launcher; nil starts it for real.
	Launch func(bin string, args []string) error
	// OnDesktop reports whether this process runs in a desktop session; nil
	// asks Windows.
	OnDesktop func() (bool, error)
}

// NewService returns this user's sign-in entry.
func NewService(cfg ServiceConfig, _ Runner) (Service, error) {
	return &RunKey{Cfg: cfg, Key: startupKey, ApprovedKey: approvedKey, OwnHome: os.Getenv("CRAVV_HOME") != ""}, nil
}

func (r *RunKey) value() (string, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, r.Key, registry.QUERY_VALUE)
	if err != nil {
		return "", err
	}
	defer k.Close()
	v, _, err := k.GetStringValue(runValueName)
	return v, err
}

// entry returns the launcher of this state folder's entry. other is the state
// folder of an entry that belongs to another one. Both are empty without an
// entry, and for a value cravv-connect did not make.
func (r *RunKey) entry() (launcher, other string, err error) {
	v, err := r.value()
	if errors.Is(err, registry.ErrNotExist) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("startup entry: %w", err)
	}
	launcher, home, ok := parseStartup(v)
	switch {
	case !ok:
		return "", "", nil
	case !strings.EqualFold(filepath.Clean(home), filepath.Clean(r.Cfg.CravvHome)):
		return "", home, nil
	}
	return launcher, "", nil
}

// Installed reports whether the entry starts the daemon of this state folder.
func (r *RunKey) Installed() bool {
	launcher, _, err := r.entry()
	return err == nil && launcher != ""
}

// newEntry returns the entry Install writes for the launcher beside bin.
// There is one entry, so one that belongs to another state folder is not
// replaced.
func (r *RunKey) newEntry(bin string) (string, error) {
	dir := filepath.Dir(bin)
	if !strings.EqualFold(filepath.Base(bin), programName) {
		return "", fmt.Errorf("the program must be named %s to start at sign-in, not %s", programName, filepath.Base(bin))
	}
	launcher := filepath.Join(dir, launcherName)
	if fi, err := os.Stat(launcher); err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not in %s; it starts the daemon at sign-in and comes with every release, so install cravv-connect again", launcherName, dir)
	}
	cmd, err := startupCommand(launcher, r.Cfg.CravvHome)
	if err != nil {
		return "", err
	}
	if _, other, err := r.entry(); err != nil {
		return "", err
	} else if other != "" {
		return "", fmt.Errorf("Windows already starts the daemon with the state folder %s at sign-in, and there can be only one; "+
			"to change that, first run `cravv-connect daemon uninstall` with CRAVV_HOME set to that folder", other)
	}
	return cmd, nil
}

// CanInstall returns why Install for bin, or Start after it, would fail.
func (r *RunKey) CanInstall(bin string) error {
	if err := r.checkDesktop(); err != nil {
		return err
	}
	_, err := r.newEntry(bin)
	return err
}

// Install writes the entry for the launcher beside bin. It does not start the
// daemon: the caller first stops one that runs already. Outside a desktop
// session it refuses for a CRAVV_HOME, which is often a temporary folder: with
// an entry its daemon could no longer start there, and the entry would stay.
func (r *RunKey) Install(_ context.Context, bin string) error {
	if r.OwnHome {
		if err := r.checkDesktop(); err != nil {
			return err
		}
	}
	cmd, err := r.newEntry(bin)
	if err != nil {
		return err
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, r.Key, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("startup entry: %w", err)
	}
	defer k.Close()
	if err := k.SetStringValue(runValueName, cmd); err != nil {
		return fmt.Errorf("startup entry: %w", err)
	}
	return nil
}

// Uninstall removes the entry, unless it belongs to another state folder. One
// that is gone already is not an error.
func (r *RunKey) Uninstall(context.Context) error {
	if _, other, err := r.entry(); err != nil {
		return err
	} else if other != "" {
		return fmt.Errorf("the sign-in entry belongs to the daemon with the state folder %s and was left as it is; "+
			"`cravv-connect daemon stop` stops the one with the state folder %s", other, r.Cfg.CravvHome)
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, r.Key, registry.SET_VALUE)
	if err == nil {
		defer k.Close()
		err = k.DeleteValue(runValueName)
	}
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("startup entry: %w", err)
	}
	return nil
}

// CanStart returns why the daemon must not or cannot start from here. Outside
// a desktop session (SSH, a service) it would stay there and could never show
// the Windows Hello prompt; without an entry, one with its own CRAVV_HOME may
// still start there.
func (r *RunKey) CanStart() error {
	launcher, _, err := r.entry()
	if err != nil {
		return err
	}
	if launcher != "" || !r.OwnHome {
		if err := r.checkDesktop(); err != nil {
			return err
		}
	}
	return checkPrograms(launcher)
}

// checkDesktop returns an error outside a desktop session.
func (r *RunKey) checkDesktop() error {
	onDesktop := r.OnDesktop
	if onDesktop == nil {
		onDesktop = inDesktopSession
	}
	ok, err := onDesktop()
	if err != nil {
		return fmt.Errorf("check for a desktop session: %w", err)
	}
	if !ok {
		return errors.New("this terminal is not in a Windows desktop session (SSH, for example), and Windows Hello needs the daemon in one; " +
			"run this command in a terminal on the PC itself")
	}
	return nil
}

// Problem returns why the entry cannot start the daemon.
func (r *RunKey) Problem() error {
	launcher, _, err := r.entry()
	if err != nil {
		return err
	}
	return checkPrograms(launcher)
}

// checkPrograms checks that an entry's launcher and the program it starts
// exist; an empty launcher (no entry) is fine.
func checkPrograms(launcher string) error {
	if launcher == "" {
		return nil
	}
	for _, p := range []string{launcher, filepath.Join(filepath.Dir(launcher), programName)} {
		if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
			return fmt.Errorf("the sign-in entry needs %s, which is missing; install cravv-connect again, then run `cravv-connect daemon install`", p)
		}
	}
	return nil
}

// TurnedOff reports whether the user turned the entry off. Windows keeps that
// next to the entry: a value of the same name whose first byte is odd.
func (r *RunKey) TurnedOff() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, r.ApprovedKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	b, _, err := k.GetBinaryValue(runValueName)
	return err == nil && len(b) > 0 && b[0]&1 == 1
}

// Start runs the entry's launcher now.
func (r *RunKey) Start(context.Context) error {
	if err := r.CanStart(); err != nil {
		return err
	}
	launcher, _, err := r.entry()
	if err != nil {
		return err
	}
	if launcher == "" {
		return errors.New("there is no sign-in entry; run `cravv-connect daemon install`")
	}
	launch := r.Launch
	if launch == nil {
		launch = launchDetached
	}
	if err := launch(launcher, []string{"--home", r.Cfg.CravvHome}); err != nil {
		return fmt.Errorf("start the daemon: %w", err)
	}
	return nil
}

// Stop does nothing: Windows does not watch over the daemon, so the caller
// stops it over its connection.
func (r *RunKey) Stop(context.Context) error { return nil }

func launchDetached(bin string, args []string) error {
	cmd, err := detach.Start(exec.Command(bin, args...))
	if err != nil {
		return err
	}
	return cmd.Process.Release()
}

// inDesktopSession: services and what they start, such as an SSH server's
// shells, are in session 0, which has no desktop anyone sees.
func inDesktopSession() (bool, error) {
	var session uint32
	err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session)
	return err == nil && session != 0, err
}
