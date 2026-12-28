// The fake cravv-connect.exe, cravv-connect-background.exe and cravv-relay.exe
// of the install.ps1 tests. The daemon is a file: $FAKE_DAEMON/running.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var tag string // stamped by the tests

func exists(file string) bool {
	_, err := os.Stat(file)
	return err == nil
}

func main() {
	name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	state := os.Getenv("FAKE_DAEMON")
	running := filepath.Join(state, "running")
	switch args := strings.Join(os.Args[1:], " "); args {
	case "":
		fmt.Println(name, tag)
	case "hold": // keeps running, and its file locked, until stdin closes
		fmt.Println("holding")
		io.Copy(io.Discard, os.Stdin)
	case "daemon status", "daemon stop", "daemon start":
		log, err := os.OpenFile(filepath.Join(state, "calls"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			panic(err)
		}
		fmt.Fprintln(log, tag, args)
		log.Close()
		up := exists(running)
		fmt.Fprintln(os.Stderr, "a note on stderr is not an error")
		switch {
		case args != "daemon start" && exists(filepath.Join(state, "refuse-"+os.Args[2])):
			fmt.Fprintln(os.Stderr, "error: the daemon is running with other rights than this window, so it refuses this command.")
			os.Exit(1)
		case args == "daemon status" && exists(filepath.Join(state, "mute")):
			fmt.Fprintln(os.Stderr, "error: timeout")
			os.Exit(1)
		case args == "daemon status" && up:
			fmt.Println("Daemon is running (relay offline).")
		case args == "daemon status":
			fmt.Println("Daemon is not running.")
		case args == "daemon start":
			os.WriteFile(running, nil, 0o600)
			fmt.Println("Daemon started.")
		default:
			// What goes wrong while an installer waits for the stop: another
			// installer comes along, or staged files disappear.
			for end := time.Now().Add(time.Minute); exists(filepath.Join(state, "pause")) && time.Now().Before(end); {
				os.WriteFile(filepath.Join(state, "paused"), nil, 0o600)
				time.Sleep(20 * time.Millisecond)
			}
			if pattern, err := os.ReadFile(filepath.Join(state, "vanish")); err == nil {
				exe, _ := os.Executable()
				files, _ := os.ReadDir(filepath.Dir(exe))
				for _, f := range files {
					if ok, _ := filepath.Match(string(pattern), f.Name()); ok {
						os.Remove(filepath.Join(filepath.Dir(exe), f.Name()))
					}
				}
			}
			if exists(filepath.Join(state, "stuck")) {
				fmt.Fprintln(os.Stderr, "error: daemon did not stop within 10s")
				os.Exit(1)
			}
			if !up {
				fmt.Println("Daemon is not running.")
				return
			}
			os.Remove(running)
			fmt.Println("Daemon stopped.")
		}
	default:
		os.Exit(2)
	}
}
