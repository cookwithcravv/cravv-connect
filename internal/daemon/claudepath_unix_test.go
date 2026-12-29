//go:build unix

package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// ResolveClaude finds claude as FindClaude does, and says whether it did.
func TestResolveClaude(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "claude")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	noenv := func(string) string { return "" }
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == EnvClaude {
				return v
			}
			return ""
		}
	}
	nowhere := func(string) (string, error) { return "", errors.New("not found") }
	onPath := func(string) (string, error) { return exe, nil }
	for _, c := range []struct {
		name   string
		getenv func(string) string
		look   func(string) (string, error)
		home   string
		want   string
		ok     bool
	}{
		{"CRAVV_CLAUDE", env(exe), nowhere, "", exe, true},
		{"CRAVV_CLAUDE missing", env(filepath.Join(dir, "gone")), onPath, "", filepath.Join(dir, "gone"), false},
		{"PATH", noenv, onPath, "", exe, true},
		{"nowhere", noenv, nowhere, t.TempDir(), "claude", false},
	} {
		got, ok := ResolveClaude(c.getenv, c.look, c.home)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: %q %v, want %q %v", c.name, got, ok, c.want, c.ok)
		}
		if FindClaude(c.getenv, c.look, c.home) != got {
			t.Errorf("%s: FindClaude differs", c.name)
		}
	}
}
