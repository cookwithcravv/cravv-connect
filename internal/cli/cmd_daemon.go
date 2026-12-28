package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/ipc"
	"github.com/cookwithcravv/cravv-connect/internal/logfile"
	"github.com/spf13/cobra"
)

func init() { Register(newDaemonCmd) }

func init() {
	RegisterDaemon(newDaemonRunCmd)
	RegisterDaemon(newDaemonStartCmd)
	RegisterDaemon(newDaemonStopCmd)
	RegisterDaemon(newDaemonStatusCmd)
}

// startWait is how long `daemon start` waits for the socket to answer. A
// daemon started through launchd right after a stop can take several
// seconds (the store opens, the PAM self-test may run).
var startWait = 15 * time.Second

// stderrTailLines is how much of the daemon's stderr log a failed start shows.
const stderrTailLines = 10

func newDaemonCmd(env *Env) *cobra.Command {
	cmd := &cobra.Command{Use: "daemon", Short: "Run or control the background daemon"}
	for _, f := range daemonFactories {
		cmd.AddCommand(f(env))
	}
	return cmd
}

func newDaemonRunCmd(env *Env) *cobra.Command {
	var logFile string
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run the daemon in the foreground",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			paths, err := env.Paths()
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			var out io.Writer = env.Stderr
			if logFile != "" {
				// Rotated at 10 MiB, 3 old files kept.
				f, err := logfile.Open(logFile, logfile.DefaultMaxBytes, logfile.DefaultKeep)
				if err != nil {
					return fmt.Errorf("open log file: %w", err)
				}
				defer f.Close()
				out = f
			}
			// The daemon writes daemon.pid itself once it owns the socket.
			logger := slog.New(slog.NewJSONHandler(out, nil))
			logger.Info("daemon starting", "home", paths.Home)
			if err := env.RunDaemon(ctx, paths, logger); err != nil {
				logger.Error("daemon exited", "err", err)
				return err
			}
			logger.Info("daemon stopped")
			return nil
		},
	}
	cmd.Flags().StringVar(&logFile, "log-file", "", "write the log to this file, rotated at 10 MiB (3 old files kept), instead of stderr")
	return cmd
}

// daemonUp reports whether the daemon answers on its socket.
func daemonUp(ctx context.Context, env *Env) bool {
	ok, _ := daemonAnswers(ctx, env, nil)
	return ok
}

func newDaemonStartCmd(env *Env) *cobra.Command {
	return &cobra.Command{
		Use: "start",
		Short: onWindows("Start the daemon; restarts one of another version",
			"Start the daemon (through launchd or systemd when installed); restarts one of another version"),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			up, err := daemonAnswers(ctx, env, nil)
			if err != nil {
				return err
			}
			if up {
				restarted, err := restartOutdated(ctx, env)
				if err != nil || restarted {
					return err
				}
				fmt.Fprintln(env.Stdout, "Daemon is already running.")
				return nil
			}
			if err := startDaemon(ctx, env); err != nil {
				return err
			}
			fmt.Fprintln(env.Stdout, "Daemon started.")
			return nil
		},
	}
}

// startDaemon starts the daemon (through the login service when installed,
// else as a detached process) and waits until it answers.
func startDaemon(ctx context.Context, env *Env) error {
	paths, err := env.Paths()
	if err != nil {
		return err
	}
	// The daemon refuses to run without a relay: say so now, not after
	// waiting for a daemon that cannot come up.
	if err := canStart(env, paths); err != nil {
		return err
	}
	if _, err := daemonAnswers(ctx, env, nil); err != nil {
		return err // one runs already
	}
	var exited <-chan struct{} // nil (never ready) for the login service
	if env.Service != nil && env.Service.Installed() {
		if err := env.Service.Start(ctx); err != nil {
			return err
		}
	} else {
		exe, err := env.Executable()
		if err != nil {
			return err
		}
		// The daemon rotates its own log; the spawn's output file only
		// catches crash output.
		if exited, err = env.Spawn(exe, []string{"daemon", "run", "--log-file", paths.Log}, paths.StderrLog()); err != nil {
			return err
		}
	}
	// done ends the wait: the daemon answers, or it never will. silent is set
	// while one holds the connection and does not answer (only on Windows): it
	// may still be starting, but if the wait ends like this, it is the reason.
	var silent error
	done := func() (bool, error) {
		err := askStatus(ctx, env, nil)
		silent = nil
		if errors.Is(err, ipc.ErrNoAnswer) {
			silent = err
		}
		return err == nil || unreachable(err) != nil, unreachable(err)
	}
	deadline := time.Now().Add(startWait)
	for time.Now().Before(deadline) {
		if ok, err := done(); ok {
			return err
		}
		select {
		case <-exited:
			if ok, err := done(); ok { // another daemon won the socket
				return err
			}
			if silent != nil {
				return silent
			}
			return fmt.Errorf("the daemon exited while starting; see %s%s", paths.Log, stderrTail(paths.StderrLog()))
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	if silent != nil {
		return silent
	}
	return fmt.Errorf("daemon did not start within %s; see %s and %s%s", startWait, paths.Log, paths.StderrLog(),
		stderrTail(paths.StderrLog()))
}

// stderrTail returns the last lines of the daemon's stderr log, indented
// under a heading, or "" when there is nothing to show.
func stderrTail(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return ""
	}
	lines = lines[max(0, len(lines)-stderrTailLines):]
	for i, l := range lines {
		lines[i] = "  " + terminalSafe(l)
	}
	return "\nLast lines of " + path + ":\n" + strings.Join(lines, "\n")
}

// daemonAnswers asks the daemon for its status, stored in st unless that is
// nil, and reports whether it answered. The only errors are those of
// unreachable.
func daemonAnswers(ctx context.Context, env *Env, st *ipc.StatusResult) (bool, error) {
	err := askStatus(ctx, env, st)
	return err == nil, unreachable(err)
}

// askStatus is daemonAnswers with the reason why the daemon did not answer.
func askStatus(ctx context.Context, env *Env, st *ipc.StatusResult) error {
	c, err := connect(ctx, env)
	if err != nil {
		return err
	}
	defer c.Close()
	var result any
	if st != nil {
		result = st
	}
	return c.Call(ctx, ipc.MethodStatus, nil, result)
}

// unreachable returns err if it means that this process can neither talk to a
// daemon nor start one: the daemon runs with other rights and refuses this
// process, or another user's program holds its name. Neither may count as "not
// running". Any other error gives nil. Both happen only on Windows.
func unreachable(err error) error {
	if errors.Is(err, ipc.ErrOtherRights) || errors.Is(err, ipc.ErrForeignPipe) {
		return err
	}
	return nil
}

// orUnknown names a version for people: a daemon from before v2 reports none.
func orUnknown(v string) string {
	if v == "" {
		return "unknown"
	}
	return v
}

// restartOutdated restarts a running daemon whose version is not this
// binary's (an upgrade replaced the binary under it), so the CLI and the
// daemon speak the same version. A daemon that reports no version (v1)
// counts as another version. It reports whether it restarted one.
func restartOutdated(ctx context.Context, env *Env) (bool, error) {
	var st ipc.StatusResult
	ok, err := daemonAnswers(ctx, env, &st)
	now := BuildVersion()
	if err != nil || !ok || st.Version == now {
		return false, err
	}
	paths, err := env.Paths()
	if err != nil {
		return false, err
	}
	if err := canStart(env, paths); err != nil {
		return false, fmt.Errorf("the daemon was left running (it runs %s, this is %s) because it could not be started again: %w",
			orUnknown(st.Version), now, err)
	}
	if err := stopDaemon(ctx, env); err != nil {
		return false, fmt.Errorf("restart the daemon (it runs %s, this is %s): %w", orUnknown(st.Version), now, err)
	}
	if err := startDaemon(ctx, env); err != nil {
		return false, fmt.Errorf("restart the daemon (it ran %s, this is %s): %w", orUnknown(st.Version), now, err)
	}
	fmt.Fprintf(env.Stdout, "Restarted the daemon (was %s, now %s).\n", orUnknown(st.Version), now)
	var again ipc.StatusResult
	if ok, _ := daemonAnswers(ctx, env, &again); ok && again.Version != now {
		fmt.Fprintf(env.Stderr, "Warning: the daemon still reports version %s: its %s runs another binary. "+
			"Run `cravv-connect daemon install` to point it at this one.\n", terminalSafe(orUnknown(again.Version)),
			onWindows("sign-in entry", "login service"))
	}
	return true, nil
}

// stopWait is how long `daemon stop` waits for the daemon to go away.
var stopWait = 10 * time.Second

func newDaemonStopCmd(env *Env) *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: "Stop the daemon",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			stopped, err := stopDaemonReport(cmd.Context(), env)
			if err != nil {
				return err
			}
			if stopped {
				fmt.Fprintln(env.Stdout, "Daemon stopped.")
			} else {
				fmt.Fprintln(env.Stdout, "Daemon is not running.")
			}
			return nil
		},
	}
}

// stopDaemon stops the daemon if it runs.
func stopDaemon(ctx context.Context, env *Env) error {
	_, err := stopDaemonReport(ctx, env)
	return err
}

// stopDaemonReport stops the daemon: through the login service when one is
// installed, then over its socket if a daemon still answers there (one
// started by hand). A Windows sign-in entry does not know whether the daemon
// runs, so there only the connection counts. It reports whether anything was
// stopped.
func stopDaemonReport(ctx context.Context, env *Env) (bool, error) {
	return stopDaemonOn(ctx, env, runtime.GOOS)
}

func stopDaemonOn(ctx context.Context, env *Env, goos string) (bool, error) {
	paths, err := env.Paths()
	if err != nil {
		return false, err
	}
	// Read now: the daemon removes its pid file before its process ends.
	pid, hasPID := readPID(paths.PIDFile())
	if _, ok := signIn(env); !ok && env.Service != nil && env.Service.Installed() {
		if err := env.Service.Stop(ctx); err != nil {
			return false, err
		}
		if !daemonUp(ctx, env) {
			// The socket is gone; wait for the process too, so a start right
			// after never races the old daemon.
			return true, waitGone(ctx, func() bool {
				pid, ok := readPID(paths.PIDFile())
				return !ok || processGone(pid)
			})
		}
	}
	// Only a daemon that answers on the socket is stopped: a pid file
	// alone may name an unrelated process that reused the pid.
	c, err := connect(ctx, env)
	if errors.Is(err, ipc.ErrNoAnswer) {
		return false, err // it may be running
	}
	if err != nil {
		return false, unreachable(err)
	}
	if s, ok := c.(serverPIDer); ok {
		// Only on Windows. It is the process that answers, whatever the file says.
		if p, ok := s.ServerPID(); ok {
			pid, hasPID = p, true
		}
	}
	err = c.Call(ctx, ipc.MethodStatus, nil, nil)
	if err == nil {
		err = c.Call(ctx, ipc.MethodDaemonShutdown, nil, nil)
	} else if errors.Is(err, ipc.ErrClosed) {
		c.Close()
		return false, nil
	}
	c.Close()
	switch {
	case err == nil || errors.Is(err, ipc.ErrClosed):
		if err := waitGone(ctx, func() bool {
			if goos != "windows" {
				// Not the process: in a container that does not reap, a
				// daemon that ended keeps its pid as a zombie.
				_, err := os.Stat(paths.Socket)
				return errors.Is(err, os.ErrNotExist)
			}
			// Windows locks the program's file until the process has ended.
			return !ipc.Reachable(paths.Socket) && (!hasPID || processGone(pid))
		}); err != nil {
			return false, err
		}
	case ipc.IsKind(err, ipc.KindBadRequest):
		// An older daemon without daemon.shutdown: signal the pid it recorded.
		if err := stopByPID(ctx, paths.PIDFile()); err != nil {
			return false, err
		}
	default:
		return false, err
	}
	return true, nil
}

// serverPIDer is a connection that knows the daemon's process (ipc.Client on
// Windows).
type serverPIDer interface{ ServerPID() (pid int, ok bool) }

// waitGone polls gone until it reports true or stopWait passes.
func waitGone(ctx context.Context, gone func() bool) error {
	deadline := time.Now().Add(stopWait)
	for !gone() {
		if time.Now().After(deadline) {
			return fmt.Errorf("daemon did not stop within %s", stopWait)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return nil
}

// readPID returns the process named in pid file pf; ok is false when the
// file is missing or unreadable.
func readPID(pf string) (pid int, ok bool) {
	b, err := os.ReadFile(pf)
	if err != nil {
		return 0, false
	}
	pid, err = strconv.Atoi(strings.TrimSpace(string(b)))
	return pid, err == nil && pid > 0
}

// stopByPID asks the process named in pf to exit and waits until it has.
func stopByPID(ctx context.Context, pf string) error {
	b, err := os.ReadFile(pf)
	if err != nil {
		return fmt.Errorf("daemon cannot be stopped over its socket and has no readable pid file: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return fmt.Errorf("bad pid file %s", pf)
	}
	if err := terminatePID(pid); err != nil {
		return err
	}
	return waitGone(ctx, func() bool { return processGone(pid) })
}

func newDaemonStatusCmd(env *Env) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show whether the daemon is running",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			warn := func() {
				if s, ok := signIn(env); ok {
					if err := s.Problem(); err != nil {
						fmt.Fprintf(env.Stdout, "Warning: %s\n", terminalSafe(err.Error()))
					}
				}
			}
			c, err := connect(ctx, env)
			if err != nil {
				if errors.Is(err, ipc.ErrNoAnswer) {
					return err // it may be running
				}
				if err := unreachable(err); err != nil {
					return err
				}
				fmt.Fprintln(env.Stdout, "Daemon is not running.")
				warn()
				return nil
			}
			defer c.Close()
			var st ipc.StatusResult
			if err := c.Call(ctx, ipc.MethodStatus, nil, &st); err != nil {
				return err
			}
			relay := "offline"
			if st.RelayConnected {
				relay = "connected"
			}
			fmt.Fprintf(env.Stdout, "Daemon is running (relay %s).\n", relay)
			warn()
			return nil
		},
	}
}
