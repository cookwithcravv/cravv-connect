// Package cli implements the cravv-connect command line: human commands, the
// JSON agent commands, and the entry points for the daemon, mcp and hook modes.
package cli

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"runtime"

	"github.com/cookwithcravv/cravv-connect/internal/app"
	"github.com/cookwithcravv/cravv-connect/internal/config"
	"github.com/cookwithcravv/cravv-connect/internal/detach"
	"github.com/cookwithcravv/cravv-connect/internal/install"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
	"github.com/cookwithcravv/cravv-connect/internal/privfile"
	"github.com/cookwithcravv/cravv-connect/internal/store"
	"github.com/cookwithcravv/cravv-connect/internal/store/sqlite"
)

// Caller is the daemon connection the commands use (satisfied by *ipc.Client).
type Caller interface {
	Call(ctx context.Context, method string, params, result any) error
	Close() error
}

// ServiceManager starts and stops an installed launchd or systemd service.
// Task 24 provides the implementation; nil means none is available.
type ServiceManager interface {
	Installed() bool
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
}

// Env holds every side effect the commands need, so tests can replace them.
type Env struct {
	Stdin        io.Reader
	Stdout       io.Writer
	Stderr       io.Writer
	Prompt       Prompter
	Paths        func() (config.Paths, error)
	Dial         func(ctx context.Context) (Caller, error)
	Getwd        func() (string, error)
	Hostname     func() (string, error)
	OpenSettings func(dbPath string) (store.SettingsStore, func() error, error)
	RunDaemon    func(ctx context.Context, paths config.Paths, logger *slog.Logger) error
	// Spawn starts a detached process; exited is closed when it exits.
	Spawn        func(exe string, args []string, logPath string) (exited <-chan struct{}, err error)
	Executable   func() (string, error)
	Service      ServiceManager
	ServiceSetup ServiceInstaller  // installs the login service; nil when unsupported
	Agents       *install.Registry // agent installers; nil disables `install`
	Setup        SetupSystem       // network and processes for `setup`; nil uses the real ones

	// GOOS is the system the commands run on; empty means this one.
	GOOS string
	// Console opens the console a person is looking at, to show them the number
	// of a Windows Hello prompt. It fails when there is none. Nil outside
	// Windows: no prompt is ever started then.
	Console func() (io.WriteCloser, error)
}

func (e *Env) goos() string {
	if e.GOOS != "" {
		return e.GOOS
	}
	return runtime.GOOS
}

// ServiceInstaller installs and removes the login service.
type ServiceInstaller interface {
	Install(ctx context.Context, bin string) error
	Uninstall(ctx context.Context) error
}

// DefaultEnv wires the real terminal, socket, store and process functions.
func DefaultEnv() *Env {
	env := &Env{
		Stdin:    os.Stdin,
		Stdout:   os.Stdout,
		Stderr:   os.Stderr,
		Prompt:   TTYPrompter{},
		Paths:    config.ResolvePaths,
		Getwd:    os.Getwd,
		Hostname: os.Hostname,
		RunDaemon: func(ctx context.Context, paths config.Paths, logger *slog.Logger) error {
			return app.Run(ctx, paths, logger, BuildVersion())
		},
		Spawn:      spawnDetached,
		Executable: os.Executable,
		Console:    openConsole,
		OpenSettings: func(dbPath string) (store.SettingsStore, func() error, error) {
			db, err := sqlite.Open(dbPath)
			if err != nil {
				return nil, nil, err
			}
			return db, db.Close, nil
		},
	}
	env.Dial = func(ctx context.Context) (Caller, error) {
		p, err := env.Paths()
		if err != nil {
			return nil, err
		}
		return ipc.DialContext(ctx, p.Socket)
	}
	return env
}

// spawnDetached starts exe detached from this process, with output appended to
// logPath. The returned channel is closed if the process exits while this
// one still runs (it keeps running after this process exits).
func spawnDetached(exe string, args []string, logPath string) (<-chan struct{}, error) {
	logf, err := privfile.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY)
	if err != nil {
		return nil, err
	}
	defer logf.Close()
	cmd := exec.Command(exe, args...)
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd, err = detach.Start(cmd)
	if err != nil {
		return nil, err
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	return exited, nil
}
