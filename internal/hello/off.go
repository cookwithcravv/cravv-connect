package hello

import "context"

// Off is an Asker that is never available. New returns it outside Windows;
// tests use it so that none of them can show a prompt.
type Off struct{}

func (Off) Available() bool { return false }

func (Off) Ask(context.Context, string) error { return ErrUnavailable }
