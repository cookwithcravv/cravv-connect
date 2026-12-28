package cli

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
)

// processGone reports whether the process with this pid has exited. When
// Windows does not say (another user's process), it counts as running.
func processGone(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_INVALID_PARAMETER) // no such process
	}
	defer windows.CloseHandle(h)
	// An exited process stays known while anyone holds a handle to it.
	ev, err := windows.WaitForSingleObject(h, 0)
	return err == nil && ev == windows.WAIT_OBJECT_0
}

// terminatePID always refuses. Windows has no polite signal, and a recorded
// pid may by now belong to another program.
func terminatePID(pid int) error {
	return fmt.Errorf("the daemon does not answer a stop request, and cravv-connect does not end processes by ID on Windows; "+
		"end cravv-connect.exe in Task Manager (its recorded process ID is %d)", pid)
}
