package e2e

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/config"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// buildBinary builds cravv-connect into a temporary folder.
func buildBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "cravv-connect.exe") // Windows only runs it with the ending
	out, err := exec.Command("go", "build", "-o", bin, "github.com/cookwithcravv/cravv-connect/cmd/cravv-connect").CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// mcpWithWakeFile runs `cravv-connect mcp` for a new node with one shared
// chat. It returns the process, its client and the chat's wake file.
func mcpWithWakeFile(t *testing.T, bin string) (*exec.Cmd, *mcp.ClientSession, string) {
	t.Helper()
	n := NewNode(t, NewRelay(t), "alice", NodeOptions{})
	cmd := exec.Command(bin, "mcp", "--project-dir", n.Proj)
	cmd.Env = append(os.Environ(), config.EnvHome+"="+n.Dir, "CLAUDE_CODE_SESSION_ID=chat-sig")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	client := mcp.NewClient(&mcp.Implementation{Name: "claude-code", Version: "1"}, nil)
	cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "session_share", Arguments: map[string]any{"name": "lead"}})
	if err != nil || res.IsError {
		t.Fatalf("session_share: %+v, %v", res, err)
	}
	var out struct {
		Listener string `json:"listener"`
	}
	if err := json.Unmarshal([]byte(res.Content[0].(*mcp.TextContent).Text), &out); err != nil {
		t.Fatal(err)
	}
	_, file, ok := strings.Cut(out.Listener, " listen --wake-file ")
	if !ok {
		t.Fatalf("listener %q", out.Listener)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("no wake file after share: %v", err)
	}
	return cmd, cs, file
}

// wantWakeFileRemoved waits until the wake file is gone and exited is closed.
func wantWakeFileRemoved(t *testing.T, file string, exited <-chan struct{}) {
	t.Helper()
	Eventually(t, 10*time.Second, "the wake file is removed", func() bool {
		_, err := os.Stat(file)
		return os.IsNotExist(err)
	})
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("cravv-connect mcp did not exit")
	}
}

// An agent that quits closes the server's stdin: the chat's wake file goes.
func TestMCPRemovesTheWakeFileWhenTheAgentLeaves(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	_, cs, file := mcpWithWakeFile(t, buildBinary(t))
	exited := make(chan struct{})
	go func() { cs.Close(); close(exited) }()
	wantWakeFileRemoved(t, file, exited)
}
