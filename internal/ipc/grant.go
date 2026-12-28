package ipc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
)

// One-shot approvals (Windows Hello). A person approves one call: one
// connection, one method, one set of params. approval.start leaves a grant
// on the connection, and dispatch uses it up for the matching call.
//
// What is approved, matched and run is always the canonical form of the
// params: decoded into the method's own type and encoded again. The JSON a
// client sent is never compared or shown, because Go reads it more loosely
// than a person would (key case is ignored, the last duplicate wins).

// GrantTTL is how long an approval can be used once it was given.
const GrantTTL = time.Minute

// Methods of one-shot approvals. They are registered everywhere; where
// Windows Hello cannot be used they answer hello_unavailable.
const (
	// MethodApprovalStart shows the person a prompt for one call this
	// connection is about to make.
	MethodApprovalStart = "approval.start"
	// MethodApprovalWait waits for the person's answer.
	MethodApprovalWait = "approval.wait"
	// MethodApprovalCancel withdraws the prompt, or the approval if it was
	// given and not used.
	MethodApprovalCancel = "approval.cancel"
)

// ApprovalStartParams is the call to approve.
type ApprovalStartParams struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// ApprovalStartResult carries the 4-digit number the prompt shows too, so
// the person can tell this prompt from one that something else caused.
type ApprovalStartResult struct {
	ID     string `json:"id"`
	Number string `json:"number"`
}

// ApprovalWaitParams names a prompt this connection started (approval.wait
// and approval.cancel).
type ApprovalWaitParams struct {
	ID string `json:"id"`
}

// Recheck runs when a grant is used. It fails when what was approved is no
// longer what the call would do.
type Recheck func(ctx context.Context) (Approved, error)

// Approved is what an approved call runs with.
type Approved struct {
	Params json.RawMessage // what the handler gets
	// Target is what the approval was about, in the daemon's own terms: a
	// session's ID where the params only have its name.
	Target string
}

type grant struct {
	method  string
	params  json.RawMessage // canonical
	recheck Recheck
	expires time.Time
}

// allowance lets follow-up calls of an approved one through.
type allowance struct {
	method  string
	match   func(canonical json.RawMessage) bool
	expires time.Time
}

// Grant allows one call of method with exactly these canonical params on
// this connection within ttl.
func (c *ConnState) Grant(method string, canonical json.RawMessage, recheck Recheck, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock.Now()
	c.grants = slices.DeleteFunc(c.grants, func(g grant) bool { return !now.Before(g.expires) })
	c.grants = append(c.grants, grant{method: method, params: slices.Clone(canonical), recheck: recheck, expires: now.Add(ttl)})
}

// takeGrant removes and returns the grant for this call. Taking it is what
// uses it up, so of several calls running at once only one gets it.
func (c *ConnState) takeGrant(method string, canonical json.RawMessage) (grant, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock.Now()
	for i, g := range c.grants {
		if g.method == method && now.Before(g.expires) && bytes.Equal(g.params, canonical) {
			c.grants = slices.Delete(c.grants, i, i+1)
			return g, true
		}
	}
	return grant{}, false
}

// AllowCalls lets calls of method whose canonical params match through on
// this connection for ttl. It is for the follow-ups of an approved call
// that need no approval of their own, such as pair.await after pair.start.
func (c *ConnState) AllowCalls(method string, match func(canonical json.RawMessage) bool, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock.Now()
	c.allowed = slices.DeleteFunc(c.allowed, func(a allowance) bool { return !now.Before(a.expires) })
	c.allowed = append(c.allowed, allowance{method: method, match: match, expires: now.Add(ttl)})
}

func (c *ConnState) callAllowed(method string, canonical json.RawMessage) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock.Now()
	return slices.ContainsFunc(c.allowed, func(a allowance) bool {
		return a.method == method && now.Before(a.expires) && a.match(canonical)
	})
}

// DropGrants takes back every approval that was not used yet.
func (c *ConnState) DropGrants() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.grants = nil
}

type authorizationKey struct{}

// authorization marks the context of one request on one connection.
type authorization struct {
	cs      *ConnState
	granted bool // by a one-shot grant, not as a follow-up
	target  string
}

func withAuthorization(ctx context.Context, a authorization) context.Context {
	return context.WithValue(ctx, authorizationKey{}, a)
}

// ByApproval reports whether an approval, not the password, allowed the
// request ctx belongs to.
func ByApproval(ctx context.Context) bool {
	_, ok := ctx.Value(authorizationKey{}).(authorization)
	return ok
}

// ApprovedTarget is Approved.Target of the grant this request used up.
func ApprovedTarget(ctx context.Context) string {
	a, _ := ctx.Value(authorizationKey{}).(authorization)
	return a.target
}

// Authorized reports whether a person allowed this request: the password
// window of the connection is open, or this very request was approved.
func Authorized(ctx context.Context, cs *ConnState) bool {
	a, ok := ctx.Value(authorizationKey{}).(authorization)
	return ok && a.cs == cs || cs.Unlocked()
}

// Granted reports whether this request used up a one-shot grant. Its params
// are then the ones Recheck returned.
func Granted(ctx context.Context, cs *ConnState) bool {
	a, ok := ctx.Value(authorizationKey{}).(authorization)
	return ok && a.cs == cs && a.granted
}

// RegisterApprovable names the params type of a method, the one its handler
// decodes into, so grants and follow-ups can match its calls.
func (s *Server) RegisterApprovable(method string, newParams func() any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.approvable[method]; dup {
		panic("ipc: duplicate approvable method " + method)
	}
	s.approvable[method] = newParams
}

func (s *Server) paramsOf(method string) (any, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	f, ok := s.approvable[method]
	if !ok {
		return nil, false
	}
	return f(), true
}

// Canonical decodes raw the way method's handler does and encodes the
// result: two calls that mean the same have the same canonical params.
func (s *Server) Canonical(method string, raw json.RawMessage) (json.RawMessage, error) {
	p, ok := s.paramsOf(method)
	if !ok {
		return nil, fmt.Errorf("%w: %q cannot be approved on its own", ErrBadRequest, method)
	}
	if err := decodeParams(raw, p); err != nil {
		return nil, err
	}
	return json.Marshal(p)
}

// CanonicalStrict is Canonical for params a person is about to be asked
// about. It refuses a key that is not spelled exactly like one of the
// method's params, or that comes twice: an honest client sends neither.
func (s *Server) CanonicalStrict(method string, raw json.RawMessage) (json.RawMessage, error) {
	c, err := s.Canonical(method, raw)
	if err != nil {
		return nil, err
	}
	if raw = bytes.TrimSpace(raw); len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return c, nil
	}
	p, _ := s.paramsOf(method)
	known := jsonFields(reflect.TypeOf(p).Elem())
	// raw is one valid JSON object: Canonical decoded it into a struct.
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("%w: invalid params: %v", ErrBadRequest, err)
	}
	seen := map[string]bool{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("%w: invalid params: %v", ErrBadRequest, err)
		}
		key, _ := t.(string)
		if !known[key] || seen[key] {
			return nil, fmt.Errorf("%w: unknown or repeated param %q", ErrBadRequest, key)
		}
		seen[key] = true
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, fmt.Errorf("%w: invalid params: %v", ErrBadRequest, err)
		}
	}
	return c, nil
}

// jsonFields returns the names of a params struct's fields. Params are flat
// structs of plain values, so there is nothing nested to look into.
func jsonFields(t reflect.Type) map[string]bool {
	out := map[string]bool{}
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		out[name] = true
	}
	return out
}

// authorize finds what allows this call besides the password window: a
// grant, which it uses up, or an allowance. It returns the request's context
// and the params the handler gets.
func (s *Server) authorize(ctx context.Context, cs *ConnState, method string, raw json.RawMessage) (context.Context, json.RawMessage, error) {
	if !cs.hasApprovals() {
		return ctx, raw, nil
	}
	canonical, err := s.Canonical(method, raw)
	if err != nil {
		return ctx, raw, nil // the gate and the handler answer it
	}
	if g, ok := cs.takeGrant(method, canonical); ok {
		now, err := g.recheck(ctx)
		if err != nil {
			return ctx, raw, err
		}
		return withAuthorization(ctx, authorization{cs: cs, granted: true, target: now.Target}), now.Params, nil
	}
	if cs.callAllowed(method, canonical) {
		return withAuthorization(ctx, authorization{cs: cs}), canonical, nil
	}
	return ctx, raw, nil
}

func (c *ConnState) hasApprovals() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.grants) > 0 || len(c.allowed) > 0
}
