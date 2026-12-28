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

	"github.com/Microsoft/go-winio"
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

// The other way round works as well on Windows Server 2025. Where Windows
// keeps the daemon from reading the user of an elevated process, the daemon
// refuses and the client must say why; it must never look like no daemon.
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
	reachable, moreRights := false, false
	if ready {
		if c, err := dial(context.Background(), path); err == nil {
			moreRights = c.(*clientPipe).moreRights
			c.Close()
		}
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
		if err != nil && !errors.Is(err, ErrOtherRights) {
			t.Fatalf("ping = %v, want an answer or ErrOtherRights", err)
		}
	}
	if !moreRights {
		t.Fatal("the client does not know that it has more rights than the daemon")
	}
	if !reachable {
		t.Fatal("the running daemon counts as not reachable")
	}
}

// ErrOtherRights is only for a client with more rights that the daemon closed
// without an answer.
func TestPipeRefusalSaysWhy(t *testing.T) {
	for _, c := range []struct {
		name                 string
		moreRights, answered bool
		want                 error
	}{
		{"more rights, no answer", true, false, ErrOtherRights},
		{"more rights, served before", true, true, ErrClosed},
		{"same rights", false, false, ErrClosed},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := pipePathFor(t)
			ln, err := Listen(path)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { pingServer(io.Discard).Serve(ctx, ln); close(done) }()
			defer func() { cancel(); <-done }()
			if !c.answered {
				pretendToBe(t, otherSID(t)) // the daemon refuses every client
			}
			conn, err := winio.DialPipeContext(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			cl := NewClient(&clientPipe{Conn: conn, moreRights: c.moreRights})
			defer cl.Close()
			callCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			err = cl.Call(callCtx, "ping", nil, nil)
			if c.answered {
				if err != nil {
					t.Fatal(err)
				}
				cancel() // the daemon stops
				<-cl.Done()
				err = cl.Call(callCtx, "ping", nil, nil)
			}
			if !errors.Is(err, c.want) {
				t.Fatalf("Call = %v, want %v", err, c.want)
			}
		})
	}
}
