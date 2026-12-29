package hello

import (
	"errors"
	"testing"
)

// Only Verified approves. Everything else, including a value Windows may add
// later, is an error the caller can act on.
func TestOnlyVerifiedApproves(t *testing.T) {
	cases := []struct {
		result int32
		want   error
	}{
		{0, nil},             // Verified
		{1, ErrUnavailable},  // DeviceNotPresent
		{2, ErrUnavailable},  // NotConfiguredForUser
		{3, ErrUnavailable},  // DisabledByPolicy
		{4, ErrBusy},         // DeviceBusy
		{5, ErrCancelled},    // RetriesExhausted
		{6, ErrCancelled},    // Canceled
		{7, ErrCancelled},    // not known today
		{-1, ErrCancelled},   // never written by Windows
		{1000, ErrCancelled}, // not known today
	}
	for _, c := range cases {
		err := resultError(c.result)
		if c.want == nil {
			if err != nil {
				t.Errorf("resultError(%d) = %v, want nil", c.result, err)
			}
			continue
		}
		if !errors.Is(err, c.want) {
			t.Errorf("resultError(%d) = %v, want %v", c.result, err, c.want)
		}
	}
}
