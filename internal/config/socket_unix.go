//go:build unix

package config

import "path/filepath"

func socketPath(home string) string { return filepath.Join(home, "daemon.sock") }
