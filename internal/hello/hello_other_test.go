//go:build !windows

package hello

import (
	"context"
	"errors"
	"testing"
)

func TestNoHelloOutsideWindows(t *testing.T) {
	a := New()
	if a.Available() {
		t.Error("Available() = true")
	}
	if err := a.Ask(context.Background(), "x"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Ask = %v, want ErrUnavailable", err)
	}
}
