package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"github.com/cookwithcravv/cravv-connect/internal/config"
)

func pipePathFor(t *testing.T) string { return config.SocketPath(shortDir(t)) }

// otherSID is a user that is not the one running the test (the built-in
// Guests group, which owns no process).
func otherSID(t *testing.T) *windows.SID {
	t.Helper()
	sid, err := windows.CreateWellKnownSid(windows.WinBuiltinGuestsSid)
	if err != nil {
		t.Fatal(err)
	}
	return sid
}

func pretendToBe(t *testing.T, sid *windows.SID) {
	t.Helper()
	orig := selfSID
	selfSID = func() (*windows.SID, error) { return sid, nil }
	t.Cleanup(func() { selfSID = orig })
}

// connected listens on a new pipe and returns both ends of one connection.
func connected(t *testing.T) (server, client net.Conn) {
	t.Helper()
	path := pipePathFor(t)
	ln, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	accepted := make(chan net.Conn, 1)
	go func() {
		c, _ := ln.Accept()
		accepted <- c
	}()
	client, err = dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	if server = <-accepted; server == nil {
		t.Fatal("accept failed")
	}
	t.Cleanup(func() { server.Close() })
	return server, client
}

// The access list is read back from the open pipe: this user owns it, this
// user has the only entry, and nothing is inherited.
func TestPipeAccessListOnlyCurrentUser(t *testing.T) {
	self, err := selfSID()
	if err != nil {
		t.Fatal(err)
	}
	server, client := connected(t)
	for name, c := range map[string]net.Conn{"server": server, "client": client} {
		h, ok := pipeHandle(c)
		if !ok {
			t.Fatalf("%s end has no handle", name)
		}
		sd, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT,
			windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		if owner, _, err := sd.Owner(); err != nil || owner == nil || !owner.Equals(self) {
			t.Fatalf("%s: owner %v, %v; want %s", name, owner, err, self)
		}
		if control, _, err := sd.Control(); err != nil || control&windows.SE_DACL_PROTECTED == 0 {
			t.Fatalf("%s: control %#x, %v: the access list can inherit", name, control, err)
		}
		dacl, _, err := sd.DACL()
		if err != nil || dacl == nil {
			t.Fatalf("%s: access list %v, %v", name, dacl, err)
		}
		if dacl.AceCount != 1 {
			t.Fatalf("%s: %d entries in %s, want 1", name, dacl.AceCount, sd)
		}
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, 0, &ace); err != nil {
			t.Fatal(err)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !sid.Equals(self) {
			t.Fatalf("%s: access list %s, want only %s", name, sd, self)
		}
	}
}

func TestPipeSecondListenerFails(t *testing.T) {
	path := pipePathFor(t)
	ln, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	// Nobody accepts yet: a daemon that is just starting.
	if _, err := Listen(path); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second Listen before Accept: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	if _, err := Listen(path); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second Listen: %v", err)
	}
	ln.Close()
	again, err := Listen(path)
	if err != nil {
		t.Fatalf("Listen after the first closed: %v", err)
	}
	again.Close()
}

func TestListenRefusesAPathThatIsNoPipe(t *testing.T) {
	path := shortDir(t) + `\d.sock`
	if _, err := Listen(path); err == nil {
		t.Fatal("Listen accepted a file path")
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Dial(path); err == nil {
		t.Fatal("Dial opened a file")
	}
}

// Another user may take the pipe's name first. The client finds out from the
// pipe's owner and sends nothing.
func TestPipeRefusesForeignOwner(t *testing.T) {
	path := pipePathFor(t)
	ln, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	type read struct {
		n   int
		err error
	}
	got := make(chan read, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			got <- read{0, err}
			return
		}
		defer c.Close()
		n, err := c.Read(make([]byte, 16))
		got <- read{n, err}
	}()
	pretendToBe(t, otherSID(t))
	if _, err := Dial(path); !errors.Is(err, ErrForeignPipe) || errors.Is(err, ErrDaemonNotRunning) {
		t.Fatalf("Dial = %v, want ErrForeignPipe", err)
	}
	// The client may be gone before Accept noticed it, and Accept then waits
	// for the next one. Closing the listener ends that wait, but not a read on
	// a connection that stayed open.
	time.AfterFunc(500*time.Millisecond, func() { ln.Close() })
	select {
	case r := <-got:
		if r.n != 0 || r.err == nil {
			t.Fatalf("the pipe's owner received %d bytes, %v", r.n, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the refused connection stayed open")
	}
}

// A pipe this user may not even open belongs to someone else too, and a
// daemon does not start beside it.
func TestPipeRefusesForeignName(t *testing.T) {
	path := pipePathFor(t)
	ln, err := winio.ListenPipe(path, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;BG)"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go ln.Accept()
	if _, err := Dial(path); !errors.Is(err, ErrForeignPipe) {
		t.Fatalf("Dial = %v, want ErrForeignPipe", err)
	}
	if _, err := Listen(path); !errors.Is(err, ErrForeignPipe) {
		t.Fatalf("Listen = %v, want ErrForeignPipe", err)
	}
	if Reachable(path) {
		t.Fatal("another user's pipe counts as our daemon")
	}
}

func TestPipePeerPID(t *testing.T) {
	server, _ := connected(t)
	if pid, err := peerPID(server); err != nil || pid != os.Getpid() {
		t.Fatalf("peerPID = %d, %v; want %d", pid, err, os.Getpid())
	}
	if err := verifyPeer(server); err != nil {
		t.Fatalf("own process refused: %v", err)
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if _, err := peerPID(a); !errors.Is(err, errNoPeerProcess) {
		t.Fatalf("in-process connection: %v", err)
	}
	if err := verifyPeer(a); err == nil {
		t.Fatal("a connection without a process was accepted")
	}
}

// A client knows the daemon's process, so it can wait for its end.
func TestPipeServerPID(t *testing.T) {
	s := NewServer(Options{})
	c, err := Dial(startServer(t, s))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if pid, ok := c.ServerPID(); !ok || pid != os.Getpid() {
		t.Fatalf("ServerPID = %d, %v; want %d", pid, ok, os.Getpid())
	}
}

// A connection from another user is closed before any request is read.
func TestPipeServeRejectsOtherUser(t *testing.T) {
	s := NewServer(Options{})
	s.Register("ping", func(context.Context, *ConnState, json.RawMessage) (any, error) { return "pong", nil }, 0)
	path := startServer(t, s)
	c, err := winio.DialPipeContext(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	cl := NewClient(c)
	defer cl.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := cl.Call(ctx, "ping", nil, nil); err != nil {
		t.Fatalf("call as the same user: %v", err)
	}
	pretendToBe(t, otherSID(t)) // the daemon now runs as someone else
	c, err = winio.DialPipeContext(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	cl2 := NewClient(c)
	defer cl2.Close()
	if err := cl2.Call(ctx, "ping", nil, nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("call from another user: %v, want ErrClosed", err)
	}
}

// Closing a connection ends a read that waits on it, on both ends.
func TestPipeCancelUnblocksRead(t *testing.T) {
	for _, side := range []string{"server", "client"} {
		t.Run(side, func(t *testing.T) {
			server, client := connected(t)
			c := server
			if side == "client" {
				c = client
			}
			done := make(chan error, 1)
			go func() {
				_, err := c.Read(make([]byte, 1))
				done <- err
			}()
			time.Sleep(100 * time.Millisecond) // let the read start
			c.Close()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("the read returned data")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the read still waits after Close")
			}
		})
	}
}

// What the daemon wrote before it closed still arrives, as on a unix socket.
func TestPipeKeepsWhatWasWrittenBeforeClose(t *testing.T) {
	server, client := connected(t)
	if _, err := server.Write([]byte("bye")); err != nil {
		t.Fatal(err)
	}
	server.Close()
	b := make([]byte, 8)
	if n, err := client.Read(b); err != nil || string(b[:n]) != "bye" {
		t.Fatalf("read %q, %v", b[:n], err)
	}
}

// The next daemon can listen although a client of the last one is still
// there: it lets go of the pipe as soon as it notices the end.
func TestPipeListenAfterServerLeavesClientOpen(t *testing.T) {
	path := pipePathFor(t)
	ln, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(Options{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Serve(ctx, ln); close(done) }()
	c, err := Dial(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	cancel()
	<-done
	<-c.Done()
	again, err := Listen(path)
	if err != nil {
		t.Fatalf("Listen while an old client is open: %v", err)
	}
	again.Close()
}

// A client that is stuck and never reads must not block the next daemon
// either.
func TestPipeListenAfterServerLeavesStuckClient(t *testing.T) {
	path := pipePathFor(t)
	ln, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(Options{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Serve(ctx, ln); close(done) }()
	c, err := winio.DialPipeContext(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	cancel()
	<-done
	again, err := Listen(path)
	if err != nil {
		t.Fatalf("Listen while a stuck client is open: %v", err)
	}
	again.Close()
}

// A daemon restarts while clients keep trying to connect: the name may be
// taken for a moment after the last daemon closed it.
func TestPipeListenAgainWhileClientsDial(t *testing.T) {
	path := pipePathFor(t)
	stop := make(chan struct{})
	var dialers sync.WaitGroup
	for range 4 {
		dialers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				if c, err := Dial(path); err == nil {
					c.Close()
				}
			}
		})
	}
	defer func() { close(stop); dialers.Wait() }()
	for round := range 100 {
		ln, err := Listen(path)
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { NewServer(Options{}).Serve(ctx, ln); close(done) }()
		time.Sleep(5 * time.Millisecond)
		cancel()
		<-done
	}
}
