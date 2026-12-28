package cli

import (
	"errors"
	"os"
	"slices"
	"testing"
	"time"
)

// guardedRead runs guardConsole with a recorder for what it does.
func guardedRead(t *testing.T, interrupts chan os.Signal, read func() error) ([]string, error) {
	t.Helper()
	var steps []string
	type result struct{ err error }
	done := make(chan result, 1)
	go func() {
		err := guardConsole(interrupts, func() { steps = append(steps, "restore") }, func() { steps = append(steps, "exit") }, read)
		done <- result{err}
	}()
	select {
	case r := <-done:
		return steps, r.err
	case <-time.After(5 * time.Second):
		t.Fatal("guardConsole did not return")
		return nil, nil
	}
}

func TestGuardConsoleRestoresAfterTheRead(t *testing.T) {
	fail := errors.New("no console")
	for _, want := range []error{nil, fail} {
		steps, err := guardedRead(t, make(chan os.Signal, 1), func() error { return want })
		if err != want || !slices.Equal(steps, []string{"restore"}) {
			t.Errorf("read returning %v: steps %v, err %v", want, steps, err)
		}
	}
}

// Ctrl+C while the read is blocked: the read never returns, and the console
// must be itself again before the process ends.
func TestGuardConsoleRestoresOnInterrupt(t *testing.T) {
	interrupts := make(chan os.Signal, 1)
	block := make(chan struct{})
	defer close(block)
	steps, _ := guardedRead(t, interrupts, func() error {
		interrupts <- os.Interrupt
		<-block
		return nil
	})
	if len(steps) < 2 || steps[0] != "restore" || steps[1] != "exit" {
		t.Fatalf("steps %v", steps)
	}
}

// Ctrl+C can also end the read with an error just before the signal arrives.
// It is still an interrupt, not a failed prompt.
func TestGuardConsoleInterruptAfterTheReadFailed(t *testing.T) {
	interrupts := make(chan os.Signal, 1)
	steps, _ := guardedRead(t, interrupts, func() error {
		time.AfterFunc(20*time.Millisecond, func() { interrupts <- os.Interrupt })
		return errors.New("aborted")
	})
	if !slices.Contains(steps, "exit") {
		t.Fatalf("steps %v", steps)
	}
}

// Ctrl+C and Enter at the same moment: the person still asked to stop.
func TestGuardConsoleInterruptWithASuccessfulRead(t *testing.T) {
	for range 20000 { // whichever of the two is seen first
		interrupts := make(chan os.Signal, 1)
		steps, _ := guardedRead(t, interrupts, func() error {
			interrupts <- os.Interrupt
			return nil
		})
		if len(steps) < 2 || steps[0] != "restore" || steps[1] != "exit" {
			t.Fatalf("steps %v", steps)
		}
	}
}

func TestStopRelayCommand(t *testing.T) {
	for goos, want := range map[string]string{
		"darwin": "pkill -x cravv-relay", "linux": "pkill -x cravv-relay", "windows": "taskkill /F /IM cravv-relay.exe",
	} {
		if got := stopRelayCommand(goos); got != want {
			t.Errorf("%s: %q, want %q", goos, got, want)
		}
	}
}
