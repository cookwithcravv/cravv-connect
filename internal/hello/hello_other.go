//go:build !windows

package hello

// New returns an Asker that is never available.
func New() Asker { return Off{} }
