//go:build !windows

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "cravv-connect-background only runs on Windows.")
	os.Exit(1)
}
