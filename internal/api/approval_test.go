package api

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/hello"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

func init() { ipc.RegisterErrorKind(hello.ErrUnavailable, ipc.KindHelloUnavailable) }

// fApproval approves at once. suffix changes what Describe says, as a
// change in the daemon would.
type fApproval struct {
	mu     sync.Mutex
	on     bool
	suffix string
	next   int
	texts  []string
	closed []uint64
}

func (f *fApproval) Available() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.on
}
func (f *fApproval) Describe(_ context.Context, method string, c json.RawMessage) (Approval, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if method == ipc.MethodPairAwait {
		return Approval{}, badRequest("not approvable")
	}
	a := Approval{Text: method + " " + string(c) + f.suffix, Params: c}
	if method == ipc.MethodResume {
		a.Target = "since"
	}
	if method == ipc.MethodAllowPathAdd {
		a.Params = json.RawMessage(`{"path":` + strconv.Quote(abs("/real")) + `}`)
	}
	return a, nil
}
func (f *fApproval) Start(_ uint64, _, text string, onApprove func() error) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	f.texts = append(f.texts, text)
	return strconv.Itoa(f.next), "0042", onApprove()
}
func (f *fApproval) Wait(context.Context, uint64, string) error   { return nil }
func (f *fApproval) Cancel(context.Context, uint64, string) error { return nil }
func (f *fApproval) ConnClosed(conn uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, conn)
}
func (f *fApproval) set(on bool, suffix string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.on, f.suffix = on, suffix
}

func helloHarness(t *testing.T) *harness {
	h := newHarness(t)
	h.w.ap.set(true, "")
	return h
}

// approve runs approval.start and approval.wait for a call.
func approve(t *testing.T, c *ipc.Client, method string, params any) {
	t.Helper()
	raw, _ := json.Marshal(params)
	var r ipc.ApprovalStartResult
	if err := c.Call(bg, ipc.MethodApprovalStart, ipc.ApprovalStartParams{Method: method, Params: raw}, &r); err != nil {
		t.Fatalf("approval.start %s: %v", method, err)
	}
	if err := c.Call(bg, ipc.MethodApprovalWait, ipc.ApprovalWaitParams{ID: r.ID}, nil); err != nil {
		t.Fatalf("approval.wait %s: %v", method, err)
	}
}

func wantAuthRequired(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, core.ErrAuthRequired) {
		t.Fatalf("%s: %v, want auth_required", what, err)
	}
}

// Every human-only method works with an approval, once, and the handler sees
// it as authorized (the fakes refuse otherwise).
func TestApprovedCallsRunOnce(t *testing.T) {
	h := helloHarness(t)
	c := h.dial(t)
	for _, call := range []struct {
		method string
		params any
	}{
		{ipc.MethodPairStart, ipc.Empty{}},
		{ipc.MethodJoinStart, ipc.JoinStartParams{Code: "CRAVV-7K3F-9QXM-TR2A"}},
		{ipc.MethodPairFinalize, ipc.PairFinalizeParams{PendingID: "P1", Alias: "gpu"}},
		{ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: "T1", Approve: true}},
		{ipc.MethodApprovalsList, ipc.Empty{}},
		{ipc.MethodLinkPermit, ipc.LinkPermissionParams{Link: 2, Permission: "tasks-auto"}},
		{ipc.MethodAllowPathAdd, ipc.AllowPathParams{Path: abs("/link")}},
		{ipc.MethodResume, ipc.Empty{}},
		{ipc.MethodResetIdentity, ipc.Empty{}},
	} {
		wantAuthRequired(t, call.method+" before", c.Call(bg, call.method, call.params, nil))
		approve(t, c, call.method, call.params)
		if err := c.Call(bg, call.method, call.params, nil); err != nil {
			t.Fatalf("%s approved: %v", call.method, err)
		}
		wantAuthRequired(t, call.method+" again", c.Call(bg, call.method, call.params, nil))
	}
	h.w.mu.Lock()
	defer h.w.mu.Unlock()
	if !slices.Contains(h.w.calls, "resume approved since") {
		t.Fatalf("resume did not get its target: %v", h.w.calls)
	}
	if !slices.Contains(h.w.calls, "allow exactly "+abs("/real")) {
		t.Fatalf("the shown folder was not the one stored: %v", h.w.calls)
	}
}

// link.decide has no gate: its handler tells the daemon whether a person
// allowed the call.
func TestApprovedLinkDecide(t *testing.T) {
	h := helloHarness(t)
	c := h.dial(t)
	p := ipc.LinkDecideParams{Link: 2, Accept: true}
	approve(t, c, ipc.MethodLinkDecide, p)
	for _, authorized := range []string{"true", "false"} {
		if err := c.Call(bg, ipc.MethodLinkDecide, p, nil); err != nil {
			t.Fatal(err)
		}
		if got := h.w.lw.last(); got != `decide "" 2 true  `+authorized {
			t.Fatalf("got %q, want authorized %s", got, authorized)
		}
	}
}

func TestApprovalStartRefusesUnknownAndDuplicateKeys(t *testing.T) {
	h := helloHarness(t)
	c := h.dial(t)
	for _, raw := range []string{
		`{"link":3,"permission":"messages","permission":"tasks-auto"}`,
		`{"link":3,"Permission":"tasks-auto","permission":"messages"}`,
		`{"link":3,"permission":"messages","why":"trust me"}`,
	} {
		err := c.Call(bg, ipc.MethodApprovalStart, ipc.ApprovalStartParams{Method: ipc.MethodLinkPermit, Params: json.RawMessage(raw)}, nil)
		if !ipc.IsKind(err, ipc.KindBadRequest) {
			t.Errorf("%s: %v", raw, err)
		}
	}
	for _, m := range []string{"", ipc.MethodStatus, ipc.MethodPairAwait, ipc.MethodOffersSet, ipc.MethodApprovalStart} {
		if err := c.Call(bg, ipc.MethodApprovalStart, ipc.ApprovalStartParams{Method: m}, nil); !ipc.IsKind(err, ipc.KindBadRequest) {
			t.Errorf("method %q: %v", m, err)
		}
	}
	if len(h.w.ap.texts) != 0 {
		t.Fatalf("prompts shown: %v", h.w.ap.texts)
	}
}

func TestApprovalPromptIsTheCanonicalForm(t *testing.T) {
	h := helloHarness(t)
	c := h.dial(t)
	approve(t, c, ipc.MethodLinkPermit, json.RawMessage(`{ "permission":"tasks\u002dask", "link":3 }`))
	if got := h.w.ap.texts[0]; got != `link.permit {"link":3,"permission":"tasks-ask"}` {
		t.Fatalf("prompt %q", got)
	}
}

func TestApprovalRefusedWhenTheTextChanged(t *testing.T) {
	h := helloHarness(t)
	c := h.dial(t)
	p := ipc.LinkPermissionParams{Link: 2, Permission: "tasks-auto"}
	approve(t, c, ipc.MethodLinkPermit, p)
	h.w.ap.set(true, " (renamed)")
	if err := c.Call(bg, ipc.MethodLinkPermit, p, nil); err == nil || err.Error() != ErrApprovalChanged.Error() {
		t.Fatalf("changed: %v", err)
	}
	h.w.ap.set(true, "")
	wantAuthRequired(t, "after a refused use", c.Call(bg, ipc.MethodLinkPermit, p, nil))
}

func TestPairStartApprovalCoversItsAwaitOnly(t *testing.T) {
	h := helloHarness(t)
	c := h.dial(t)
	approve(t, c, ipc.MethodPairStart, ipc.Empty{})
	if err := c.Call(bg, ipc.MethodPairStart, nil, nil); err != nil {
		t.Fatal(err)
	}
	await := func(c *ipc.Client, id string) error {
		return c.Call(bg, ipc.MethodPairAwait, ipc.PairAwaitParams{PendingID: id}, nil)
	}
	for range 2 {
		if err := await(c, "P1"); err != nil {
			t.Fatal(err)
		}
	}
	wantAuthRequired(t, "another pairing", await(c, "P2"))
	wantAuthRequired(t, "another connection", await(h.dial(t), "P1"))
	wantAuthRequired(t, "finalize", c.Call(bg, ipc.MethodPairFinalize, ipc.PairFinalizeParams{PendingID: "P1", Alias: "gpu"}, nil))
	h.clock.Advance(core.RoomTTL + time.Minute) // the joiner came late
	if err := await(c, "P1"); err != nil {
		t.Fatal(err)
	}
}

func TestListApprovalCoversDenyingOnly(t *testing.T) {
	h := helloHarness(t)
	c := h.dial(t)
	approve(t, c, ipc.MethodApprovalsList, ipc.Empty{})
	if err := c.Call(bg, ipc.MethodApprovalsList, nil, nil); err != nil {
		t.Fatal(err)
	}
	decide := func(c *ipc.Client, raw string) error {
		return c.Call(bg, ipc.MethodApprovalsDecide, json.RawMessage(raw), nil)
	}
	for _, id := range []string{"T1", "T2"} {
		if err := decide(c, `{"task_id":"`+id+`","approve":false}`); err != nil {
			t.Fatal(err)
		}
		if h.w.lastCall() != "deny "+id {
			t.Fatalf("last call %q", h.w.lastCall())
		}
	}
	wantAuthRequired(t, "approving", decide(c, `{"task_id":"T1","approve":true}`))
	wantAuthRequired(t, "approving in disguise", decide(c, `{"task_id":"T1","approve":false,"Approve":true}`))
	wantAuthRequired(t, "another connection", decide(h.dial(t), `{"task_id":"T1","approve":false}`))
	h.clock.Advance(10 * time.Minute)
	wantAuthRequired(t, "after 10 minutes", decide(c, `{"task_id":"T1","approve":false}`))
}

// Follow-ups come from an approval only: with the password nothing outlives
// its window.
func TestPasswordLeavesNoFollowUps(t *testing.T) {
	h := helloHarness(t)
	c := h.dial(t)
	unlock(t, c)
	if err := c.Call(bg, ipc.MethodPairStart, nil, nil); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(core.UnlockTTL)
	wantAuthRequired(t, "await", c.Call(bg, ipc.MethodPairAwait, ipc.PairAwaitParams{PendingID: "P1"}, nil))
}

func TestApprovalsAnswerUnavailable(t *testing.T) {
	h := newHarness(t)
	for _, c := range []*ipc.Client{h.dial(t), h.session(t)} {
		if err := c.Call(bg, ipc.MethodApprovalStart, ipc.ApprovalStartParams{Method: "x"}, nil); !ipc.IsKind(err, ipc.KindHelloUnavailable) {
			t.Fatalf("start: %v", err)
		}
	}
}

func TestApprovalsAreForHumanConnections(t *testing.T) {
	h := helloHarness(t)
	err := h.session(t).Call(bg, ipc.MethodApprovalStart, ipc.ApprovalStartParams{Method: ipc.MethodPairStart}, nil)
	if !ipc.IsKind(err, ipc.KindBadRequest) {
		t.Fatalf("agent connection: %v", err)
	}
}

func TestNoPromptForACallTheKillSwitchRefuses(t *testing.T) {
	h := helloHarness(t)
	c := h.dial(t)
	if err := c.Call(bg, ipc.MethodKill, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(bg, ipc.MethodApprovalStart, ipc.ApprovalStartParams{Method: ipc.MethodPairStart}, nil); !errors.Is(err, core.ErrKilled) {
		t.Fatalf("pair.start while killed: %v", err)
	}
	approve(t, c, ipc.MethodResume, ipc.Empty{})
	if err := c.Call(bg, ipc.MethodResume, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestClosedConnectionIsReported(t *testing.T) {
	h := helloHarness(t)
	c := h.dial(t)
	approve(t, c, ipc.MethodPairStart, ipc.Empty{})
	c.Close()
	for range 5000 {
		h.w.ap.mu.Lock()
		n := len(h.w.ap.closed)
		h.w.ap.mu.Unlock()
		if n == 1 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the end of the connection was not reported")
}

func TestCancelTakesTheApprovalBack(t *testing.T) {
	h := helloHarness(t)
	c := h.dial(t)
	approve(t, c, ipc.MethodPairStart, ipc.Empty{})
	if err := c.Call(bg, ipc.MethodApprovalCancel, ipc.ApprovalWaitParams{ID: "1"}, nil); err != nil {
		t.Fatal(err)
	}
	wantAuthRequired(t, "after cancel", c.Call(bg, ipc.MethodPairStart, nil, nil))
}

// A password typed earlier does not let another call through while one is
// being approved.
func TestApprovalStartClosesThePasswordWindow(t *testing.T) {
	h := helloHarness(t)
	c := h.dial(t)
	unlock(t, c)
	approve(t, c, ipc.MethodPairFinalize, ipc.PairFinalizeParams{PendingID: "P1", Alias: "gpu"})
	wantAuthRequired(t, "another name", c.Call(bg, ipc.MethodPairFinalize, ipc.PairFinalizeParams{PendingID: "P1", Alias: "evil"}, nil))
	if err := c.Call(bg, ipc.MethodPairFinalize, ipc.PairFinalizeParams{PendingID: "P1", Alias: "gpu"}, nil); err != nil {
		t.Fatal(err)
	}
}

// The Hello button on the naming page closes the password window that
// started the pairing. Waiting for that pairing goes on working, no longer
// than the password would have let it.
func TestAwaitAfterPasswordStartAndHello(t *testing.T) {
	h := helloHarness(t)
	c := h.dial(t)
	unlock(t, c)
	if err := c.Call(bg, ipc.MethodPairStart, nil, nil); err != nil {
		t.Fatal(err)
	}
	approve(t, c, ipc.MethodPairFinalize, ipc.PairFinalizeParams{PendingID: "P1", Alias: "gpu"})
	await := func(id string) error {
		return c.Call(bg, ipc.MethodPairAwait, ipc.PairAwaitParams{PendingID: id}, nil)
	}
	if err := await("P1"); err != nil {
		t.Fatal(err)
	}
	wantAuthRequired(t, "another pairing", await("P2"))
	h.clock.Advance(core.UnlockTTL)
	wantAuthRequired(t, "after 10 minutes", await("P1"))
}
