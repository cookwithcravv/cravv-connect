// Package hello asks the person at the keyboard to approve something with
// Windows Hello (face, fingerprint or PIN). On other systems it is never
// available.
package hello

import (
	"context"
	"errors"
	"fmt"
)

var (
	// ErrUnavailable: Windows Hello cannot be used here (not set up, turned
	// off by a policy, no device, or this Windows lacks the call). The caller
	// falls back to the password.
	ErrUnavailable = errors.New("Windows Hello is not available")
	// ErrCancelled: the person did not approve.
	ErrCancelled = errors.New("the Windows Hello prompt was not approved")
	// ErrBusy: something else is using the Hello device.
	ErrBusy = errors.New("Windows Hello is busy")
)

// Asker shows a prompt that only the person at this machine can approve.
type Asker interface {
	// Available reports whether a prompt can be shown and approved.
	Available() bool
	// Ask shows text in a prompt and waits for the answer. It returns nil
	// only when the person approved.
	Ask(ctx context.Context, text string) error
}

// Values of Windows.Security.Credentials.UI.UserConsentVerificationResult.
// Source: Windows SDK 10.0.26100.0, winrt/windows.security.credentials.ui.h.
const (
	resultVerified             = 0
	resultDeviceNotPresent     = 1
	resultNotConfiguredForUser = 2
	resultDisabledByPolicy     = 3
	resultDeviceBusy           = 4
	resultRetriesExhausted     = 5
	resultCanceled             = 6
)

// resultError maps Windows' answer. Anything that is not Verified, known or
// not, is an error.
func resultError(result int32) error {
	switch result {
	case resultVerified:
		return nil
	case resultDeviceNotPresent:
		return fmt.Errorf("%w: no device", ErrUnavailable)
	case resultNotConfiguredForUser:
		return fmt.Errorf("%w: not set up for this user", ErrUnavailable)
	case resultDisabledByPolicy:
		return fmt.Errorf("%w: turned off by a policy", ErrUnavailable)
	case resultDeviceBusy:
		return ErrBusy
	case resultRetriesExhausted:
		return fmt.Errorf("%w: too many failed tries", ErrCancelled)
	case resultCanceled:
		return ErrCancelled
	default:
		return fmt.Errorf("%w: unknown answer %d", ErrCancelled, result)
	}
}
