package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/core"
)

const permitMethod = "permit"

// grantServer serves one approvable method that needs the password and
// answers with the params its handler got.
func grantServer() (*Server, *core.FakeClock) {
	clock := core.NewFakeClock(time.Unix(1_700_000_000, 0))
	s := NewServer(Options{Clock: clock})
	for _, m := range []string{permitMethod, "other"} {
		s.Register(m, func(ctx context.Context, cs *ConnState, p json.RawMessage) (any, error) {
			if !Authorized(ctx, cs) {
				return nil, core.ErrAuthRequired
			}
			return p, nil
		}, GateUnlock)
		s.RegisterApprovable(m, func() any { return new(LinkPermissionParams) })
	}
	return s, clock
}

func callWith(s *Server, cs *ConnState, method, params string) (string, error) {
	resp := s.dispatch(context.Background(), cs, Request{JSONRPC: Version, ID: json.RawMessage("1"), Method: method, Params: json.RawMessage(params)})
	if resp.Error != nil {
		return "", fromWire(resp.Error)
	}
	return string(resp.Result), nil
}

// allow grants the call as approval.start does once the person approved.
func allow(t *testing.T, s *Server, cs *ConnState, method, params string) {
	t.Helper()
	c, err := s.Canonical(method, json.RawMessage(params))
	if err != nil {
		t.Fatal(err)
	}
	cs.Grant(method, c, func(context.Context) (Approved, error) { return Approved{Params: c}, nil }, GrantTTL)
}

const autoParams = `{"link":3,"permission":"tasks-auto"}`

func TestGrantIsSingleUse(t *testing.T) {
	s, clock := grantServer()
	cs := NewConnState(clock)
	allow(t, s, cs, permitMethod, autoParams)
	if _, err := callWith(s, cs, permitMethod, autoParams); err != nil {
		t.Fatalf("granted call: %v", err)
	}
	if _, err := callWith(s, cs, permitMethod, autoParams); !errors.Is(err, core.ErrAuthRequired) {
		t.Fatalf("second call: %v, want auth_required", err)
	}
}

// Requests on one connection run at the same time: one grant lets exactly
// one of them through.
func TestGrantIsSingleUseUnderConcurrency(t *testing.T) {
	s, clock := grantServer()
	cs := NewConnState(clock)
	allow(t, s, cs, permitMethod, autoParams)
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if _, err := callWith(s, cs, permitMethod, autoParams); err == nil {
				ok.Add(1)
			}
		})
	}
	wg.Wait()
	if n := ok.Load(); n != 1 {
		t.Fatalf("%d calls went through on one grant", n)
	}
}

func TestGrantNeedsSameParams(t *testing.T) {
	s, clock := grantServer()
	cs := NewConnState(clock)
	allow(t, s, cs, permitMethod, autoParams)
	for _, p := range []string{
		`{"link":4,"permission":"tasks-auto"}`, `{"link":3,"permission":"tasks-ask"}`, `{"link":3}`, `{}`, ``, `null`, `[]`, `{"link":"3","permission":"tasks-auto"}`,
	} {
		if _, err := callWith(s, cs, permitMethod, p); !errors.Is(err, core.ErrAuthRequired) {
			t.Errorf("%s: %v, want auth_required", p, err)
		}
	}
	// The same values written another way are the same call.
	got, err := callWith(s, cs, permitMethod, ` { "permission" : "tasks\u002dauto" , "link":3 } `)
	if err != nil || got != autoParams {
		t.Fatalf("got %s, %v", got, err)
	}
}

// Go matches keys without case and the last one wins, so these two texts
// hold the same keys and values and mean different things. What counts is
// what the handler would decode.
func TestGrantIgnoresKeyTricks(t *testing.T) {
	s, clock := grantServer()
	cs := NewConnState(clock)
	allow(t, s, cs, permitMethod, `{"link":3,"Permission":"tasks-auto","permission":"messages"}`)
	if _, err := callWith(s, cs, permitMethod, `{"link":3,"permission":"messages","Permission":"tasks-auto"}`); !errors.Is(err, core.ErrAuthRequired) {
		t.Fatalf("swapped keys: %v, want auth_required", err)
	}
	// The handler gets what was approved, not the text that was sent.
	got, err := callWith(s, cs, permitMethod, `{"link":3,"Permission":"tasks-auto","permission":"messages"}`)
	if err != nil || got != `{"link":3,"permission":"messages"}` {
		t.Fatalf("handler got %s, %v", got, err)
	}
}

func TestCanonicalStrictRefusesTricks(t *testing.T) {
	s, _ := grantServer()
	for _, p := range []string{
		`{"link":3,"permission":"messages","permission":"tasks-auto"}`,
		`{"link":3,"Permission":"tasks-auto","permission":"messages"}`,
		`{"link":3,"Permission":"tasks-auto"}`,
		`{"link":3,"permi\u017fsion":"tasks-auto"}`,
		`{"link":3,"permission":"messages","note":"x"}`,
		`[]`, `3`, `{"link":3`, `{"link":3} {}`,
	} {
		if c, err := s.CanonicalStrict(permitMethod, json.RawMessage(p)); !errors.Is(err, ErrBadRequest) {
			t.Errorf("%s: %s, %v, want bad request", p, c, err)
		}
	}
	for _, p := range []string{autoParams, `{"permission":"tasks-auto","link":3}`} {
		if c, err := s.CanonicalStrict(permitMethod, json.RawMessage(p)); err != nil || string(c) != autoParams {
			t.Errorf("%s: %s, %v", p, c, err)
		}
	}
	if _, err := s.CanonicalStrict("status", nil); !errors.Is(err, ErrBadRequest) {
		t.Errorf("a method nobody can approve: %v", err)
	}
}

func TestGrantNeedsSameMethod(t *testing.T) {
	s, clock := grantServer()
	cs := NewConnState(clock)
	allow(t, s, cs, permitMethod, autoParams)
	if _, err := callWith(s, cs, "other", autoParams); !errors.Is(err, core.ErrAuthRequired) {
		t.Fatalf("other method: %v, want auth_required", err)
	}
}

func TestGrantNeedsSameConnection(t *testing.T) {
	s, clock := grantServer()
	allow(t, s, NewConnState(clock), permitMethod, autoParams)
	if _, err := callWith(s, NewConnState(clock), permitMethod, autoParams); !errors.Is(err, core.ErrAuthRequired) {
		t.Fatalf("other connection: %v, want auth_required", err)
	}
	// The mark on a request counts for its own connection only.
	a, b := NewConnState(clock), NewConnState(clock)
	if ctx := withAuthorization(context.Background(), authorization{cs: a, granted: true}); !Authorized(ctx, a) || Authorized(ctx, b) || Granted(ctx, b) {
		t.Fatal("the authorization of one connection counted for another")
	}
}

func TestGrantExpires(t *testing.T) {
	if GrantTTL != time.Minute {
		t.Fatalf("GrantTTL = %v", GrantTTL)
	}
	s, clock := grantServer()
	cs := NewConnState(clock)
	allow(t, s, cs, permitMethod, autoParams)
	clock.Advance(time.Minute)
	if _, err := callWith(s, cs, permitMethod, autoParams); !errors.Is(err, core.ErrAuthRequired) {
		t.Fatalf("after a minute: %v, want auth_required", err)
	}
	allow(t, s, cs, permitMethod, autoParams)
	clock.Advance(time.Minute - time.Second)
	if _, err := callWith(s, cs, permitMethod, autoParams); err != nil {
		t.Fatalf("within the minute: %v", err)
	}
}

func TestGrantDoesNotOpenPasswordWindow(t *testing.T) {
	s, clock := grantServer()
	cs := NewConnState(clock)
	var during bool
	s.Register("look", func(_ context.Context, cs *ConnState, _ json.RawMessage) (any, error) {
		during = cs.Unlocked()
		return nil, nil
	}, GateUnlock)
	s.RegisterApprovable("look", func() any { return new(Empty) })
	allow(t, s, cs, "look", `{}`)
	if _, err := callWith(s, cs, "look", ``); err != nil {
		t.Fatal(err)
	}
	if during || cs.Unlocked() {
		t.Fatal("a grant opened the password window")
	}
}

// A grant whose recheck fails is refused and gone; one that passes decides
// the params the handler gets.
func TestGrantRechecksAtUse(t *testing.T) {
	s, clock := grantServer()
	cs := NewConnState(clock)
	c, _ := s.Canonical(permitMethod, json.RawMessage(autoParams))
	changed := errors.New("changed")
	cs.Grant(permitMethod, c, func(context.Context) (Approved, error) { return Approved{}, changed }, GrantTTL)
	if _, err := callWith(s, cs, permitMethod, autoParams); err == nil || err.Error() != "changed" {
		t.Fatalf("failed recheck: %v", err)
	}
	if _, err := callWith(s, cs, permitMethod, autoParams); !errors.Is(err, core.ErrAuthRequired) {
		t.Fatalf("after a failed recheck: %v, want auth_required", err)
	}
	pinned := json.RawMessage(`{"link":3,"permission":"pinned"}`)
	cs.Grant(permitMethod, c, func(context.Context) (Approved, error) { return Approved{Params: pinned}, nil }, GrantTTL)
	if got, err := callWith(s, cs, permitMethod, autoParams); err != nil || got != string(pinned) {
		t.Fatalf("handler got %s, %v", got, err)
	}
}

// Follow-up calls (pair.await, denying a listed task) are allowed by value,
// until they expire, on their connection only.
func TestAllowCallsIsScoped(t *testing.T) {
	s, clock := grantServer()
	cs := NewConnState(clock)
	cs.AllowCalls(permitMethod, func(c json.RawMessage) bool { return string(c) == autoParams }, 10*time.Minute)
	for range 2 {
		if _, err := callWith(s, cs, permitMethod, autoParams); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := callWith(s, cs, permitMethod, `{"link":4,"permission":"tasks-auto"}`); !errors.Is(err, core.ErrAuthRequired) {
		t.Fatalf("other params: %v", err)
	}
	if _, err := callWith(s, NewConnState(clock), permitMethod, autoParams); !errors.Is(err, core.ErrAuthRequired) {
		t.Fatalf("other connection: %v", err)
	}
	clock.Advance(10 * time.Minute)
	if _, err := callWith(s, cs, permitMethod, autoParams); !errors.Is(err, core.ErrAuthRequired) {
		t.Fatalf("after 10 minutes: %v", err)
	}
}

// A managed run's connection can neither ask for approvals nor use one.
func TestManagedRunsCannotUseApprovals(t *testing.T) {
	s, clock := grantServer()
	ok := func(context.Context, *ConnState, json.RawMessage) (any, error) { return nil, nil }
	s.Register(MethodApprovalStart, ok, GateAllowWhenKilled)
	s.Register(MethodApprovalWait, ok, GateAllowWhenKilled)
	s.Register(MethodApprovalCancel, ok, GateAllowWhenKilled)
	bound, unbound := NewConnState(clock), NewConnState(clock)
	bound.SetRunBound("/p")
	unbound.setFromRun()
	for name, cs := range map[string]*ConnState{"bound": bound, "unbound": unbound} {
		allow(t, s, cs, permitMethod, autoParams)
		for _, m := range []string{MethodApprovalStart, MethodApprovalWait, MethodApprovalCancel, permitMethod} {
			if _, err := callWith(s, cs, m, autoParams); !errors.Is(err, core.ErrNotPermitted) {
				t.Errorf("%s run, %s: %v, want not_permitted", name, m, err)
			}
		}
	}
}

func TestDropGrantsAndLock(t *testing.T) {
	s, clock := grantServer()
	cs := NewConnState(clock)
	allow(t, s, cs, permitMethod, autoParams)
	cs.DropGrants()
	cs.Unlock(core.UnlockTTL)
	cs.Lock()
	if _, err := callWith(s, cs, permitMethod, autoParams); !errors.Is(err, core.ErrAuthRequired) {
		t.Fatalf("after dropping and locking: %v", err)
	}
}
