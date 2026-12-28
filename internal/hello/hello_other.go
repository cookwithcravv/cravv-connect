//go:build !windows

package hello

import "context"

// New returns an Asker that is never available.
func New() Asker { return noHello{} }

type noHello struct{}

func (noHello) Available() bool { return false }

func (noHello) Ask(context.Context, string) error { return ErrUnavailable }
