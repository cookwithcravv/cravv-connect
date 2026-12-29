package webui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/hello"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

func init() { ipc.RegisterErrorKind(hello.ErrCancelled, ipc.KindHelloCancelled) }

// person answers the prompts of a fakeDaemon.
type person struct {
	mu        sync.Mutex
	asked     []string // "method params"
	cancelled []string // prompt IDs
	answer    chan error
	grants    map[string]func()
}

func (p *person) prompts() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.asked...)
}

// withHello gives fd approval.start and approval.wait, over the real grants
// of ipc.Server.
func withHello(fd *fakeDaemon) *person {
	p := &person{answer: make(chan error, 16), grants: map[string]func(){}}
	for m, f := range map[string]func() any{
		ipc.MethodApprovalsList:   func() any { return new(ipc.Empty) },
		ipc.MethodApprovalsDecide: func() any { return new(ipc.ApprovalsDecideParams) },
		ipc.MethodPairStart:       func() any { return new(ipc.Empty) },
		ipc.MethodPairAwait:       func() any { return new(ipc.PairAwaitParams) },
		ipc.MethodPairFinalize:    func() any { return new(ipc.PairFinalizeParams) },
		ipc.MethodResume:          func() any { return new(ipc.Empty) },
	} {
		fd.srv.RegisterApprovable(m, f)
	}
	fd.srv.Register(ipc.MethodApprovalStart, ipc.Typed(func(_ context.Context, cs *ipc.ConnState, sp ipc.ApprovalStartParams) (any, error) {
		c, err := fd.srv.CanonicalStrict(sp.Method, sp.Params)
		if err != nil {
			return nil, err
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		p.asked = append(p.asked, sp.Method+" "+string(c))
		p.grants["A"] = func() {
			cs.Grant(sp.Method, c, func(context.Context) (ipc.Approved, error) { return ipc.Approved{Params: c}, nil }, ipc.GrantTTL)
			switch sp.Method { // the daemon does this in the handlers
			case ipc.MethodPairStart:
				cs.AllowCalls(ipc.MethodPairAwait, func(json.RawMessage) bool { return true }, time.Hour)
			case ipc.MethodApprovalsList:
				cs.AllowCalls(ipc.MethodApprovalsDecide, func(c json.RawMessage) bool { return strings.HasSuffix(string(c), `"approve":false}`) }, core.UnlockTTL)
			}
		}
		return ipc.ApprovalStartResult{ID: "A", Number: "4821"}, nil
	}), ipc.GateAllowWhenKilled)
	fd.srv.Register(ipc.MethodApprovalWait, ipc.Typed(func(ctx context.Context, _ *ipc.ConnState, wp ipc.ApprovalWaitParams) (any, error) {
		select {
		case err := <-p.answer:
			if err == nil {
				p.mu.Lock()
				defer p.mu.Unlock()
				p.grants[wp.ID]()
			}
			return nil, err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}), ipc.GateAllowWhenKilled)
	fd.srv.Register(ipc.MethodApprovalCancel, ipc.Typed(func(_ context.Context, cs *ipc.ConnState, wp ipc.ApprovalWaitParams) (any, error) {
		cs.DropGrants()
		p.mu.Lock()
		defer p.mu.Unlock()
		p.cancelled = append(p.cancelled, wp.ID)
		return nil, nil
	}), ipc.GateAllowWhenKilled)
	return p
}

var hiddenField = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)

// helloForm reads the form of the page between the two requests.
func helloForm(t *testing.T, r resp, action string) url.Values {
	t.Helper()
	if r.code != http.StatusOK {
		t.Fatalf("%d %s", r.code, r.body)
	}
	wantContains(t, r.body, `<p class="code">4821</p>`, `action="`+action+`" data-autosubmit`)
	form := url.Values{}
	for _, m := range hiddenField.FindAllStringSubmatch(r.body, -1) {
		form.Add(m[1], m[2])
	}
	if form.Get("hello") == "" {
		t.Fatalf("no approval in the form:\n%s", r.body)
	}
	return form
}

func helloUI(t *testing.T, fd *fakeDaemon) (*ui, *person) {
	p := withHello(fd)
	u := newUIOn(t, fd, "windows")
	u.hello.Store(true)
	return u, p
}

func TestHelloButtonOnlyWithHello(t *testing.T) {
	fd := devicesDaemon(t)
	u := newUI(t, fd)
	b := u.open()
	if page := b.get("/devices").body; strings.Contains(page, "Windows Hello") {
		t.Fatal("the button is there without Hello")
	}
	// The form field alone changes nothing then.
	wantContains(t, b.follow("/devices", "/devices/pair", url.Values{"approve_with": {"hello"}}).body, "This needs your login password.")
	u.hello.Store(true)
	wantContains(t, b.get("/devices").body, `name="approve_with" value="hello" class="secondary" formnovalidate>Approve with Windows Hello</button>`, `type="password"`)
}

func TestTasksWithHello(t *testing.T) {
	fd := approvalsDaemon(t)
	u, p := helloUI(t, fd)
	b := u.open()
	cookie := b.cookie.Value

	first := b.post("/approvals", "/approvals/tasks", url.Values{"approve_with": {"hello"}})
	form := helloForm(t, first, "/approvals/tasks")
	if len(fd.called(ipc.MethodApprovalsList)) != 0 || b.cookie.Value != cookie {
		t.Fatal("something ran before the person answered")
	}
	p.answer <- nil
	r := b.post("/approvals", "/approvals/tasks", form)
	wantContains(t, r.body, "Task <code>T1</code>", "run the tests")
	if b.cookie.Value == cookie {
		t.Fatal("the cookie did not rotate as after a password")
	}

	// Denying needs nothing more: no prompt, no password.
	r = b.post("/approvals", "/approvals/task", url.Values{"task_id": {"T1"}, "decision": {"deny"}})
	if r.code != http.StatusOK {
		t.Fatalf("deny: %d %s", r.code, r.body)
	}
	wantContains(t, r.body, "Denied task T1.", "No tasks waiting.")
	if got := p.prompts(); len(got) != 1 {
		t.Fatalf("prompts %v", got)
	}

	// Approving needs its own.
	approve := url.Values{"task_id": {"T1"}, "decision": {"approve"}}
	wantContains(t, b.follow("/approvals", "/approvals/task", approve).body, "This needs your Windows password.")
	approve.Set("approve_with", "hello")
	form = helloForm(t, b.post("/approvals", "/approvals/task", approve), "/approvals/task")
	p.answer <- nil
	wantContains(t, b.post("/approvals", "/approvals/task", form).body, "Approved task T1.")
	if got := p.prompts(); len(got) != 2 || got[1] != `approvals.decide {"task_id":"T1","approve":true}` {
		t.Fatalf("prompts %v", got)
	}

	// The connection that listed the tasks closes after 10 minutes.
	if n := u.pipes.Load(); n != 2 {
		t.Fatalf("%d daemon connections, want the session's and the tasks'", n)
	}
	u.clock.Advance(10 * time.Minute)
	u.l.sweep()
	if n := u.pipes.Load(); n != 1 {
		t.Fatalf("%d daemon connections after 10 minutes", n)
	}
	wantContains(t, b.follow("/approvals", "/approvals/task", url.Values{"task_id": {"T1"}, "decision": {"deny"}}).body, "This needs your Windows password.")
}

// What the second form says is not trusted: the grant is for what was shown.
func TestHelloFormCannotChangeTheCall(t *testing.T) {
	fd := approvalsDaemon(t)
	u, p := helloUI(t, fd)
	b := u.open()
	start := url.Values{"task_id": {"T1"}, "decision": {"approve"}, "approve_with": {"hello"}}
	form := helloForm(t, b.post("/approvals", "/approvals/task", start), "/approvals/task")
	form.Set("task_id", "T2")
	p.answer <- nil
	wantContains(t, b.follow("/approvals", "/approvals/task", form).body, "This needs your Windows password.")
	if got := fd.called(ipc.MethodApprovalsDecide); len(got) != 0 {
		t.Fatalf("decide calls %v", got)
	}
}

func TestHelloIsBoundToItsBrowserSession(t *testing.T) {
	fd := approvalsDaemon(t)
	u, p := helloUI(t, fd)
	b, other := u.open(), u.open()
	form := helloForm(t, b.post("/approvals", "/approvals/tasks", url.Values{"approve_with": {"hello"}}), "/approvals/tasks")
	stolen := url.Values{"hello": form["hello"]}
	wantContains(t, other.follow("/approvals", "/approvals/tasks", stolen).body, "This approval ended. Start again.")
	p.answer <- nil
	wantContains(t, b.post("/approvals", "/approvals/tasks", form).body, "Task <code>T1</code>")
	wantContains(t, b.follow("/approvals", "/approvals/tasks", form).body, "This approval ended.") // used
}

func TestHelloConnectionCloses(t *testing.T) {
	fd := approvalsDaemon(t)
	u, p := helloUI(t, fd)
	b := u.open()
	start := func() url.Values {
		return helloForm(t, b.post("/approvals", "/approvals/tasks", url.Values{"approve_with": {"hello"}}), "/approvals/tasks")
	}
	pipes := func(want int64, when string) {
		t.Helper()
		if n := u.pipes.Load(); n != want {
			t.Fatalf("%d daemon connections %s, want %d", n, when, want)
		}
	}
	form := start()
	pipes(2, "with a prompt open")
	start()
	pipes(2, "with a second prompt instead of the first")
	u.clock.Advance(2 * time.Minute)
	u.l.sweep()
	pipes(1, "after 2 minutes")
	wantContains(t, b.follow("/approvals", "/approvals/tasks", form).body, "This approval ended.")

	form = start()
	p.answer <- hello.ErrCancelled
	wantContains(t, b.follow("/approvals", "/approvals/tasks", form).body, "The Windows Hello prompt was not approved. Try again, or use your Windows password.")
	pipes(1, "after a cancelled prompt")

	start()
	for range MaxSessions {
		u.open()
	}
	pipes(MaxSessions, "after the session ended")
}

// A password typed into the field wins over the button.
func TestPasswordWinsOverTheHelloButton(t *testing.T) {
	fd := approvalsDaemon(t)
	u, p := helloUI(t, fd)
	r := u.open().post("/approvals", "/approvals/tasks", url.Values{"approve_with": {"hello"}, "password": {"pw"}})
	wantContains(t, r.body, "Task <code>T1</code>")
	if len(p.prompts()) != 0 || strings.Contains(r.body, `value="pw"`) {
		t.Fatalf("prompts %v", p.prompts())
	}
	if n := u.pipes.Load(); n != 1 {
		t.Fatalf("%d daemon connections: the password holds none", n)
	}
}

// Pairing takes two approvals, both on the pairing's own connection.
func TestPairingWithHello(t *testing.T) {
	fd := devicesDaemon(t)
	u, p := helloUI(t, fd)
	b := u.open()
	form := helloForm(t, b.post("/devices", "/devices/pair", url.Values{"approve_with": {"hello"}}), "/devices/pair")
	p.answer <- nil
	r := b.post("/devices", "/devices/pair", form)
	wantContains(t, r.body, "ABCD-2345")
	flow := flowID(t, r.body)
	r = b.post("/devices", "/devices/pair/wait", url.Values{"flow": {flow}})
	wantContains(t, r.body, "<code>NEWMACHINEID0000</code>")

	finish := url.Values{"flow": {flow}, "alias": {"gpu"}, "machine": {"NEWMACHINEID00000000"}, "approve_with": {"hello"}}
	form = helloForm(t, b.post("/devices", "/devices/pair/finish", finish), "/devices/pair/finish")
	p.answer <- hello.ErrCancelled
	r = b.post("/devices", "/devices/pair/finish", form)
	wantContains(t, r.body, "was not approved", `name="alias" value="gpu"`, "<code>NEWMACHINEID0000</code>") // still there
	form = helloForm(t, b.post("/devices", "/devices/pair/finish", finish), "/devices/pair/finish")
	p.answer <- nil
	wantContains(t, b.follow("/devices", "/devices/pair/finish", form).body, "Paired with gpu.")
	if got := p.prompts(); len(got) != 3 || got[0] != "pair.start {}" || got[2] != `pair.finalize {"pending_id":"P1","alias":"gpu"}` {
		t.Fatalf("prompts %v", got)
	}
	if n := u.pipes.Load(); n != 1 {
		t.Fatalf("%d daemon connections open after pairing", n)
	}
}

func TestManagedPageWithoutOffers(t *testing.T) {
	fd := newFakeDaemon(t)
	fd.reply(ipc.MethodManagedList, ipc.GateAllowWhenKilled, ipc.ManagedListResult{})
	fd.reply(ipc.MethodOffersList, ipc.GateAllowWhenKilled, ipc.OffersListResult{})
	fd.reply(ipc.MethodMachines, ipc.GateAllowWhenKilled, ipc.PeerListResult{Peers: []ipc.PeerView{{Alias: "mac"}}})
	u := newUI(t, fd)
	u.l.o.NoOffers = "managed sessions are not available on Windows yet"
	page := u.open().get("/managed").body
	wantContains(t, page, "Managed sessions are not available on Windows yet.")
	if strings.Contains(page, "/managed/offers/set") || strings.Contains(page, "offer below") {
		t.Fatalf("the page sends the person to an offer:\n%s", page)
	}
	u = newUI(t, fd)
	wantContains(t, u.open().get("/managed").body, "/managed/offers/set",
		`<p class="muted">No managed sessions. A paired device starts one by connecting to new:&lt;label&gt; of an offer below.</p>`)
}

func TestLockedMessageNamesTheRealTime(t *testing.T) {
	if got := message("windows", core.ErrLocked); !strings.Contains(got, "30 minutes") {
		t.Fatal(got)
	}
	if got := message("windows", errors.Join(errHelloEnded)); got != "This approval ended. Start again." {
		t.Fatal(got)
	}
}

// Every action's error goes through message.
func TestHelloMessages(t *testing.T) {
	const notYours = "If a Windows Hello prompt is open now, cancel it. It is not yours."
	if got := message("windows", &ipc.RemoteError{Kind: ipc.KindHelloBusy}); !strings.Contains(got, notYours) {
		t.Errorf("busy: %q", got)
	}
	for method, want := range map[string]string{
		ipc.MethodApprovalsDecide: "The Approvals page shows it in full. With only a PIN you cannot approve it on this PC yet.",
		ipc.MethodAllowPathAdd:    "the path of this folder",
		ipc.MethodLinkConnectAs:   "your note",
		ipc.MethodPairStart:       "With only a PIN you cannot approve it on this PC yet.",
	} {
		// The way an action's error comes to the page.
		h := &helloConn{Caller: refusing{&ipc.RemoteError{Kind: ipc.KindHelloTooLong}}, rq: &Request{}}
		got := message("windows", h.Call(context.Background(), method, nil, nil))
		if !strings.Contains(got, want) || !strings.Contains(got, "Windows password") || method != ipc.MethodApprovalsDecide && strings.Contains(got, "Approvals page") {
			t.Errorf("%s: %q", method, got)
		}
	}
}

// refusing is a daemon connection on which every call fails.
type refusing struct{ err error }

func (r refusing) Call(context.Context, string, any, any) error { return r.err }
func (refusing) Close() error                                   { return nil }
