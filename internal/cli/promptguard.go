package cli

import (
	"os"
	"time"
)

// interruptGrace is how long a failed read waits for the interrupt that may
// have caused it.
const interruptGrace = 200 * time.Millisecond

// guardConsole runs read, which may change the console's mode, and restores
// the mode however it ends. On an interrupt it restores the mode and calls
// exit without waiting for read, which stays blocked. Only Windows uses it:
// there the mode belongs to the console and outlives the process, so a Ctrl+C
// at a password prompt would leave the shell without echo.
func guardConsole(interrupts <-chan os.Signal, restore, exit func(), read func() error) error {
	finished := make(chan error, 1)
	go func() { finished <- read() }()
	interrupted := func() {
		restore()
		exit()
	}
	var err error
	select {
	case err = <-finished:
		if err != nil {
			select {
			case <-interrupts:
				interrupted()
				return err
			case <-time.After(interruptGrace):
			}
		} else {
			// Both may have arrived together.
			select {
			case <-interrupts:
				interrupted()
				return nil
			default:
			}
		}
	case <-interrupts:
		interrupted()
		return nil // only in tests: exit ends the process
	}
	restore()
	return err
}
