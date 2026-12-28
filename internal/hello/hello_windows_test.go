package hello

import (
	"context"
	"errors"
	"testing"
	"unsafe"
)

// The only test that asks Windows itself: it runs the COM calls once (the
// factories, the async operation, its result) without a prompt. The answer
// depends on the machine; a build runner has no Hello device.
func TestAvailableAsksWindows(t *testing.T) {
	var state int32
	var err error
	h := windowsHello{check: func() (int32, error) {
		state, err = checkAvailability()
		return state, err
	}}
	got := h.Available()
	t.Logf("Available() = %v, availability %d, error %v", got, state, err)
	if err != nil {
		t.Errorf("the availability check did not finish: %v", err)
	}
	if state < 0 || state > 4 {
		t.Errorf("availability %d is not a value Windows documents", state)
	}
}

func TestNotAvailableWhenTheCheckFails(t *testing.T) {
	cases := []struct {
		state int32
		err   error
		want  bool
	}{
		{0, nil, true},
		{0, errors.New("x"), false},
		{1, nil, false},
		{4, nil, false}, // busy
		{-1, nil, false},
		{9, nil, false},
	}
	for _, c := range cases {
		h := windowsHello{check: func() (int32, error) { return c.state, c.err }}
		if got := h.Available(); got != c.want {
			t.Errorf("state %d, error %v: Available() = %v", c.state, c.err, got)
		}
	}
}

// No prompt is shown for a request that already ended.
func TestAskWithEndedContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := New().Ask(ctx, "x")
	if !errors.Is(err, ErrCancelled) || !errors.Is(err, context.Canceled) {
		t.Fatalf("Ask = %v", err)
	}
}

func TestMessageLayout(t *testing.T) {
	if n := unsafe.Sizeof(msg{}); n != 48 {
		t.Fatalf("MSG is %d bytes, want 48", n)
	}
}
