package auth

import (
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/audit"
	"github.com/cookwithcravv/cravv-connect/internal/core"
)

// This system's limits, which the other guard tests use.
var limitFails, limitLock = Limits()

func TestLimits(t *testing.T) {
	for goos, want := range map[string]struct {
		failures int
		lock     time.Duration
	}{
		"windows": {2, 30 * time.Minute},
		"darwin":  {5, 15 * time.Minute},
		"linux":   {5, 15 * time.Minute},
	} {
		if n, d := LimitsOn(goos); n != want.failures || d != want.lock {
			t.Errorf("%s: %d, %v, want %d, %v", goos, n, d, want.failures, want.lock)
		}
	}
	n, d := Limits()
	if wn, wd := LimitsOn(runtime.GOOS); n != wn || d != wd {
		t.Errorf("Limits() = %d, %v", n, d)
	}
}

func TestGuardWithWindowsLimits(t *testing.T) {
	clk := core.NewFakeClock(time.Unix(1_700_000_000, 0))
	g := NewGuard(Fake{Password: "pw"}, clk, audit.Nop{}, "u")
	g.maxFails, g.lock = LimitsOn("windows")
	for i := range 2 {
		if err := g.Check("no"); !errors.Is(err, core.ErrBadPassword) {
			t.Fatalf("try %d: %v", i+1, err)
		}
	}
	if err := g.Check("pw"); !errors.Is(err, core.ErrLocked) {
		t.Fatalf("third try: %v, want locked", err)
	}
	clk.Advance(30*time.Minute - time.Second)
	if err := g.Check("pw"); !errors.Is(err, core.ErrLocked) {
		t.Fatalf("before 30 minutes: %v, want locked", err)
	}
	clk.Advance(time.Second)
	if err := g.Check("pw"); err != nil {
		t.Fatal(err)
	}
}
