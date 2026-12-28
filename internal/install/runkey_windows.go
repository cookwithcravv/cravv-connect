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

// RunKey starts the daemon at sign-in through a value under Key. Windows does
// not start it again after a crash.
type RunKey struct {
	Cfg ServiceConfig
	Key string // under HKEY_CURRENT_USER
	// Launch starts the launcher; nil starts it for real.
	Launch func(bin string, args []string) error
	// OnDesktop reports whether this process runs in a desktop session; nil
	// asks Windows.
	OnDesktop func() (bool, error)
}

// NewService returns this user's sign-in entry.
func NewService(cfg ServiceConfig, _ Runner) (Service, error) {
	return &RunKey{Cfg: cfg, Key: startupKey}, nil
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

func (r *RunKey) Installed() bool {
	v, err := r.value()
	return err == nil && v != ""
}

// Install writes the entry for the launcher beside bin. It does not start the
// daemon: the caller first stops one that runs already.
func (r *RunKey) Install(_ context.Context, bin string) error {
	dir := filepath.Dir(bin)
	if !strings.EqualFold(filepath.Base(bin), programName) {
		return fmt.Errorf("the program must be named %s to start at sign-in, not %s", programName, filepath.Base(bin))
	}
	launcher := filepath.Join(dir, launcherName)
	if fi, err := os.Stat(launcher); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not in %s; it starts the daemon at sign-in and comes with every release, so install cravv-connect again", launcherName, dir)
	}
	cmd, err := startupCommand(launcher, r.Cfg.CravvHome)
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

// Uninstall removes the entry. One that is gone already is not an error.
func (r *RunKey) Uninstall(context.Context) error {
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

// CanStart returns an error outside a desktop session (SSH, a service): a
// daemon started there would stay there and could never show the Windows Hello
// prompt.
func (r *RunKey) CanStart() error {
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
			"run `cravv-connect daemon start` in a terminal on the PC itself, or sign in there again")
	}
	return nil
}

// Start runs the entry's launcher now.
func (r *RunKey) Start(context.Context) error {
	if err := r.CanStart(); err != nil {
		return err
	}
	v, err := r.value()
	if err != nil {
		return fmt.Errorf("startup entry: %w", err)
	}
	launcher, err := launcherIn(v)
	if err != nil {
		return err
	}
	launch := r.Launch
	if launch == nil {
		launch = launchDetached
	}
	if err := launch(launcher, []string{"--home", r.Cfg.CravvHome}); err != nil {
		return fmt.Errorf("start the daemon (`cravv-connect daemon install` repairs a startup entry that points to an old folder): %w", err)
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
