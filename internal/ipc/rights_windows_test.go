package ipc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	envRightsRole = "CRAVV_TEST_RIGHTS_ROLE" // client or server
	envRightsPipe = "CRAVV_TEST_RIGHTS_PIPE"
)

func pingServer(log io.Writer) *Server {
	s := NewServer(Options{Logger: slog.New(slog.NewTextHandler(log, nil))})
	s.Register("ping", func(context.Context, *ConnState, json.RawMessage) (any, error) { return "pong", nil }, 0)
	return s
}

func ping(path string) error {
	c, err := Dial(path)
	if err != nil {
		return err
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return c.Call(ctx, "ping", nil, nil)
}

// TestRightsHelper is not a test: it is the process without administrator
// rights in the tests below.
func TestRightsHelper(t *testing.T) {
	role, path := os.Getenv(envRightsRole), os.Getenv(envRightsPipe)
	if role == "" {
		return
	}
	if windows.GetCurrentProcessToken().IsElevated() {
		t.Fatal("the helper is elevated")
	}
	switch role {
	case "client":
		if err := ping(path); err != nil {
			t.Fatal(err)
		}
	case "server":
		ln, err := Listen(path)
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout.WriteString("ready\n")
		ctx, cancel := context.WithCancel(context.Background())
		go func() { io.Copy(io.Discard, os.Stdin); cancel() }()
		if err := pingServer(os.Stderr).Serve(ctx, ln); err != nil {
			t.Fatal(err)
		}
	}
}

// normalToken is this elevated process's own token made into what the same
// user's normal programs have under User Account Control: Administrators only
// for denying, few privileges, medium integrity.
func normalToken(t *testing.T) windows.Token {
	t.Helper()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("needs administrator rights, to have both kinds of process")
	}
	var own windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(),
		windows.TOKEN_DUPLICATE|windows.TOKEN_ASSIGN_PRIMARY|windows.TOKEN_QUERY|windows.TOKEN_ADJUST_DEFAULT, &own); err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	const luaToken = 0x4
	var normal windows.Token
	r, _, err := windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken").Call(
		uintptr(own), luaToken, 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&normal)))
	if r == 0 {
		t.Fatalf("CreateRestrictedToken: %v", err)
	}
	t.Cleanup(func() { normal.Close() })
	medium, err := windows.StringToSid("S-1-16-8192")
	if err != nil {
		t.Fatal(err)
	}
	label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: medium, Attributes: windows.SE_GROUP_INTEGRITY}}
	if err := windows.SetTokenInformation(normal, windows.TokenIntegrityLevel,
		(*byte)(unsafe.Pointer(&label)), label.Size()); err != nil {
		t.Fatalf("set integrity level: %v", err)
	}
	return normal
}

func rightsHelper(t *testing.T, role, path string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestRightsHelper$")
	cmd.Env = append(os.Environ(), envRightsRole+"="+role, envRightsPipe+"="+path)
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(normalToken(t))}
	return cmd
}

// A daemon with administrator rights serves the same user's normal programs.
func TestPipeNormalClientElevatedServer(t *testing.T) {
	var log bytes.Buffer
	path := startServer(t, pingServer(&log))
	if out, err := rightsHelper(t, "client", path).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s\nserver: %s", err, out, log.String())
	}
}

// The other way round Windows may keep the daemon from reading the client's
// user. The daemon then refuses, and the client says why.
func TestPipeElevatedClientNormalServer(t *testing.T) {
	path := pipePathFor(t)
	cmd := rightsHelper(t, "server", path)
	var log bytes.Buffer
	cmd.Stderr = &log
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(out)
	ready := false
	for !ready && sc.Scan() {
		ready = strings.TrimSpace(sc.Text()) == "ready"
	}
	var first, second error
	reachable := false
	if ready {
		first, second = ping(path), ping(path)
		reachable = Reachable(path)
	}
	in.Close()
	io.Copy(io.Discard, out)
	werr := cmd.Wait()
	t.Logf("ready %v, ping: %v; %v; reachable %v; daemon: %v\n%s", ready, first, second, reachable, werr, log.String())
	if !ready || werr != nil {
		t.Fatal("the daemon without administrator rights did not run")
	}
	for _, err := range []error{first, second} {
		if !errors.Is(err, ErrOtherRights) {
			t.Fatalf("ping = %v, want ErrOtherRights", err)
		}
	}
	if !reachable {
		t.Fatal("the running daemon counts as not reachable")
	}
}
