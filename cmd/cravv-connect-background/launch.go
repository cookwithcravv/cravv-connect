// Command cravv-connect-background starts the cravv-connect daemon at Windows
// sign-in. cravv-connect.exe is a console program, so starting it directly
// would open a console window; this one is built without a console
// (-ldflags "-H=windowsgui"), starts the daemon without a window and exits.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/cookwithcravv/cravv-connect/internal/detach"
	"github.com/cookwithcravv/cravv-connect/internal/privfile"
)

// As in internal/config, which would link much more; a test compares them.
const (
	envHome       = "CRAVV_HOME"
	logName       = "daemon.log"
	stderrLogName = "daemon-stderr.log"
)

// launch starts the cravv-connect.exe in the folder of the launcher self,
// never one found in the current folder or through PATH.
func launch(self string, args []string) error {
	flags := flag.NewFlagSet("cravv-connect-background", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	home := flags.String("home", "", "state folder")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 || !filepath.IsAbs(*home) {
		return errors.New("usage: cravv-connect-background --home <full path of the state folder>")
	}
	// The daemon writes its own log. This file gets what it prints before
	// that, a crash, and the launcher's own error: nobody sees its output.
	log, err := privfile.OpenFile(filepath.Join(*home, stderrLogName), os.O_CREATE|os.O_APPEND|os.O_WRONLY)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(filepath.Join(filepath.Dir(self), "cravv-connect.exe"),
		"daemon", "run", "--log-file", filepath.Join(*home, logName))
	cmd.Env = append(os.Environ(), envHome+"="+*home)
	cmd.Dir = *home // Windows keeps a program's current folder from being deleted
	cmd.Stdout, cmd.Stderr = log, log
	if cmd, err = detach.Start(cmd); err != nil {
		err = fmt.Errorf("start the daemon: %w", err)
		fmt.Fprintln(log, "cravv-connect-background:", err)
		return err
	}
	return cmd.Process.Release()
}
