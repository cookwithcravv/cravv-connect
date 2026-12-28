//go:build unix

package e2e

import (
	"syscall"
	"testing"
)

// Review focus: `cravv-connect mcp` stopped with SIGTERM or SIGINT (an
// agent quitting) still removes the chat's wake file on its way out.
func TestMCPRemovesTheWakeFileOnSignal(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	bin := buildBinary(t)
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			cmd, cs, file := mcpWithWakeFile(t, bin)
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			exited := make(chan struct{})
			go func() { cs.Wait(); close(exited) }()
			wantWakeFileRemoved(t, file, exited)
		})
	}
}
