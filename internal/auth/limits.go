package auth

import (
	"runtime"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/core"
)

// Limits returns how many wrong passwords in a row lock the Guard, and for
// how long.
func Limits() (failures int, lock time.Duration) { return LimitsOn(runtime.GOOS) }

// LimitsOn is Limits on the system goos. On Windows every wrong password is a failed logon, and a company
// policy may lock the whole account after as few as 3 of them.
func LimitsOn(goos string) (failures int, lock time.Duration) {
	if goos == "windows" {
		return 2, 30 * time.Minute
	}
	return core.LockoutFailures, core.LockoutDuration
}
