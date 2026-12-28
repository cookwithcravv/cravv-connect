package webui

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

// A password action can be approved with Windows Hello instead. That takes
// two requests, because the page has to show the prompt's number while the
// prompt is open:
//
//  1. The form's Windows Hello button. The action runs, and its one gated
//     call becomes approval.start; the call itself is not made, whatever the
//     connection may do without it. The answer is a page with the number and
//     the same form again, hidden, which the script submits at once.
//  2. That form. It waits for the person's answer and runs the action again
//     on the same daemon connection, where the daemon now lets that one
//     call through. It must be the same call: a pairing's connection may
//     still be unlocked by the password that started it, and that must not
//     carry another one.
//
// Between them the connection stays with the browser session. The page only
// gets a random name for it.

// withdrawTimeout bounds how long taking a prompt back may take.
const withdrawTimeout = 5 * time.Second

const (
	helloField  = "hello"        // names the open prompt in the second request
	helloButton = "approve_with" // set by the button of the first
)

// errHelloPending ends the first request's action: the prompt is open.
var errHelloPending = errors.New("waiting for Windows Hello")

// errHelloEnded is returned for an approval that is used, expired or never
// was this session's.
var errHelloEnded = errors.New("this approval ended")

// helloStep is one open prompt.
type helloStep struct {
	c       Caller
	owned   bool // c is only for this action; else it is a pairing's
	id      string
	number  string
	call    string // the approved call: method and params
	path    string // the action
	token   string
	expires time.Time
	waiting bool // the second request has come
}

// wantsHello reports whether the form asks for Windows Hello. A typed
// password wins, because Enter in its field presses the form's first button.
func (rq *Request) wantsHello() bool {
	return rq.srv.hello() && rq.Form(helloButton) == "hello" && rq.HTTP.PostFormValue("password") == ""
}

// askHello wraps c for the first request.
func (rq *Request) askHello(c Caller, owned bool) *helloConn {
	rq.sess.endHello() // one prompt at a time
	return &helloConn{Caller: c, rq: rq, owned: owned}
}

// helloConn turns the action's call into a prompt for it.
type helloConn struct {
	Caller
	rq    *Request
	owned bool
}

func (h *helloConn) Call(ctx context.Context, method string, params, _ any) error {
	if h.rq.pending != nil {
		return errHelloPending
	}
	raw, err := callParams(params)
	if err != nil {
		return err
	}
	var r ipc.ApprovalStartResult
	if err := h.Caller.Call(ctx, ipc.MethodApprovalStart, ipc.ApprovalStartParams{Method: method, Params: raw}, &r); err != nil {
		return &helloRefused{method, err}
	}
	h.rq.pending = &helloStep{
		c: h.Caller, owned: h.owned, id: r.ID, number: r.Number, call: method + " " + string(raw), path: h.rq.HTTP.URL.Path,
		expires: h.rq.srv.clock.Now().Add(HelloTTL),
	}
	return errHelloPending
}

// helloRefused is why there was no prompt for a call of method.
type helloRefused struct {
	method string
	error
}

func (e *helloRefused) Unwrap() error { return e.error }

func callParams(params any) (json.RawMessage, error) {
	if params == nil {
		params = ipc.Empty{}
	}
	return json.Marshal(params)
}

// approvedConn runs the approved call first, and refuses any other in its
// place.
type approvedConn struct {
	Caller
	st   *helloStep
	mu   sync.Mutex
	done bool
}

func (a *approvedConn) Call(ctx context.Context, method string, params, result any) error {
	a.mu.Lock()
	first := !a.done
	a.done = true
	a.mu.Unlock()
	if first {
		raw, err := callParams(params)
		if err != nil {
			return err
		}
		if method+" "+string(raw) != a.st.call {
			a.st.withdraw()
			return core.ErrAuthRequired
		}
	}
	return a.Caller.Call(ctx, method, params, result)
}

// Close closes the connection, unless the open prompt keeps it or it is a
// pairing's.
func (h *helloConn) Close() error {
	if h.rq.pending != nil || !h.owned {
		return nil
	}
	return h.Caller.Close()
}

type helloFormField struct{ Name, Value string }

// helloData is the page between the two requests.
type helloData struct {
	Number string
	Action string
	Token  string
	Fields []helloFormField
}

// helloPage keeps the open prompt with the browser session and returns its
// page.
func (rq *Request) helloPage() (helloData, error) {
	st := rq.pending
	tok, err := randomToken()
	if err != nil {
		st.close()
		return helloData{}, err
	}
	st.token = tok
	if !rq.sess.setHello(st) {
		st.close()
		return helloData{}, ipc.ErrClosed
	}
	d := helloData{Number: st.number, Action: st.path, Token: tok}
	for name, values := range rq.HTTP.PostForm {
		if slices.Contains([]string{"csrf", "password", helloButton, helloField}, name) {
			continue
		}
		for _, v := range values {
			d.Fields = append(d.Fields, helloFormField{name, v})
		}
	}
	slices.SortStableFunc(d.Fields, func(a, b helloFormField) int { return strings.Compare(a.Name, b.Name) })
	return d, nil
}

// helloAnswer is the second request: it waits for the person and returns the
// connection the action may now run on. on is the connection it must be, for
// a step of a pairing; nil for an action with a connection of its own, which
// the caller then closes.
func (rq *Request) helloAnswer(ctx context.Context, on Caller) (Caller, error) {
	st := rq.sess.takeHello(rq.Form(helloField), rq.srv.clock.Now())
	if st == nil {
		return nil, errHelloEnded
	}
	if st.path != rq.HTTP.URL.Path || (on == nil) != st.owned || on != nil && on != st.c {
		rq.sess.dropHello(st)
		st.close()
		return nil, errHelloEnded
	}
	err := st.c.Call(ctx, ipc.MethodApprovalWait, ipc.ApprovalWaitParams{ID: st.id}, nil)
	rq.sess.dropHello(st)
	if err != nil {
		st.close()
		return nil, err
	}
	rq.passwordOK, rq.viaHello = true, true
	return &approvedConn{Caller: st.c, st: st}, nil
}

// close ends the prompt: with its connection, or on a pairing's connection,
// which goes on, by its ID.
func (st *helloStep) close() {
	if st.owned {
		st.c.Close()
		return
	}
	// Not in the way of the caller, which may hold the session's lock.
	go st.withdraw()
}

// withdraw takes back the prompt, or an approval that was not used.
func (st *helloStep) withdraw() {
	ctx, cancel := context.WithTimeout(context.Background(), withdrawTimeout)
	defer cancel()
	_ = st.c.Call(ctx, ipc.MethodApprovalCancel, ipc.ApprovalWaitParams{ID: st.id}, nil)
}

// setHello keeps st. It returns false if the session has ended.
func (s *uiSession) setHello(st *helloStep) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return false
	}
	s.endHelloLocked() // two first requests at once: the last one counts
	s.hello = st
	return true
}

// takeHello hands the prompt called token to the one request that waits for
// it. It stays with the session, so the session's end still closes it.
func (s *uiSession) takeHello(token string, now time.Time) *helloStep {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.hello
	if st == nil || st.token != token || st.waiting {
		return nil
	}
	if !now.Before(st.expires) {
		s.endHelloLocked()
		return nil
	}
	st.waiting = true
	return st
}

// dropHello forgets st without closing it.
func (s *uiSession) dropHello(st *helloStep) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hello == st {
		s.hello = nil
	}
}

func (s *uiSession) endHello() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.endHelloLocked()
}

func (s *uiSession) endHelloLocked() {
	if s.hello != nil {
		s.hello.close()
		s.hello = nil
	}
}

// taskHold is the tasks a Windows Hello approval showed, and the connection
// it was for: on that one the daemon lets them be denied for a while.
type taskHold struct {
	c       Caller
	tasks   []ipc.ApprovalView
	expires time.Time
}

func (s *uiSession) holdTasks(h *taskHold) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.endTasksLocked()
	if s.ended {
		h.c.Close()
		return
	}
	s.tasks = h
}

func (s *uiSession) heldTasks(now time.Time) *taskHold {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tasks != nil && !now.Before(s.tasks.expires) {
		s.endTasksLocked()
	}
	return s.tasks
}

// decided takes a task off the held list and returns the rest.
func (s *uiSession) decided(id string) []ipc.ApprovalView {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tasks == nil {
		return nil
	}
	s.tasks.tasks = slices.DeleteFunc(slices.Clone(s.tasks.tasks), func(t ipc.ApprovalView) bool { return t.TaskID == id })
	return s.tasks.tasks
}

func (s *uiSession) endTasksLocked() {
	if s.tasks != nil {
		s.tasks.c.Close()
		s.tasks = nil
	}
}

// heldForDenial returns the held tasks when the form denies one of them. The
// connection that listed them can do that with nothing more.
func (rq *Request) heldForDenial() *taskHold {
	if rq.Form("decision") != "deny" || rq.HTTP.PostFormValue("password") != "" {
		return nil
	}
	return rq.sess.heldTasks(rq.srv.clock.Now())
}

// heldTasksPage answers a decision with the tasks still held, so the next
// one needs no new approval to see them. Without held tasks it goes back to
// the Approvals page.
func (rq *Request) heldTasksPage(ctx context.Context, id, notice string) Reply {
	if rq.sess.heldTasks(rq.srv.clock.Now()) == nil {
		return Reply{Notice: notice}
	}
	rep, err := tasksPage(ctx, rq, rq.sess.decided(id), true)
	if err != nil {
		return Reply{Notice: notice}
	}
	rep.Notice = notice
	return rep
}

// capitalize upper-cases the first letter of an error text for a page.
func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
