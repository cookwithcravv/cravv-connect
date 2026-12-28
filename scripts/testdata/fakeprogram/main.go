// The fake cravv-connect.exe, cravv-connect-background.exe and cravv-relay.exe
// of the install.ps1 tests. The daemon is a file: $FAKE_DAEMON/running.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var tag string // stamped by the tests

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
		_, err = os.Stat(running)
		up := err == nil
		fmt.Fprintln(os.Stderr, "a note on stderr is not an error")
		switch {
		case args == "daemon status" && up:
			fmt.Println("Daemon is running (relay offline).")
		case args == "daemon status":
			fmt.Println("Daemon is not running.")
		case args == "daemon start":
			os.WriteFile(running, nil, 0o600)
			fmt.Println("Daemon started.")
		default:
			if _, err := os.Stat(filepath.Join(state, "stuck")); err == nil {
				fmt.Fprintln(os.Stderr, "error: daemon did not stop within 10s")
				os.Exit(1)
			}
			os.Remove(running)
			fmt.Println("Daemon stopped.")
		}
	default:
		os.Exit(2)
	}
}
