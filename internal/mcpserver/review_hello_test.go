package mcpserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/ipc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Stand-ins for the daemon's Windows Hello errors (see review_test.go).
var helloErrors = map[string]error{}

func init() {
	for _, kind := range []string{ipc.KindHelloUnavailable, ipc.KindHelloCancelled, ipc.KindHelloBusy, ipc.KindHelloBlocked, ipc.KindHelloTooLong} {
		helloErrors[kind] = errors.New("daemon says " + kind)
		ipc.RegisterErrorKind(helloErrors[kind], kind)
	}
}

// helloDaemon is a reviewDaemon on goos that answers review.hello with err,
// or accepts.
type helloDaemon struct {
	*reviewDaemon
	hmu   sync.Mutex
	asked []string
	errs  map[string]error // by item, before err
	order []string         // decisions and prompts as they came
}

func newHelloDaemon(t *testing.T, goos string, err error, items ...ipc.ReviewItemView) *helloDaemon {
	h := &helloDaemon{errs: map[string]error{}}
	h.reviewDaemon = newReviewDaemon(t, items...)
	h.goos = goos
	h.handle(ipc.MethodReviewHello, ipc.GateSession, func(_ *ipc.ConnState, raw json.RawMessage) (any, error) {
		var p ipc.ReviewItemParams
		json.Unmarshal(raw, &p)
		h.hmu.Lock()
		defer h.hmu.Unlock()
		h.asked = append(h.asked, p.Item)
		decided, _ := h.got()
		h.order = append(h.order, fmt.Sprintf("%s after %d answers", p.Item, len(decided)))
		if e := h.errs[p.Item]; e != nil {
			return nil, e
		}
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(p.Item, "task-") {
			return ipc.ReviewDecideResult{Item: p.Item, Outcome: "approved", Link: 2}, nil
		}
		return ipc.ReviewDecideResult{Item: p.Item, Outcome: "accepted", Link: 3, Permission: "tasks-ask"}, nil
	})
	return h
}

func (h *helloDaemon) prompts() []string {
	h.hmu.Lock()
	defer h.hmu.Unlock()
	return slices.Clone(h.asked)
}

// No form on Windows: the daemon asks with Windows Hello, and no code is ever
// asked for or talked about.
func TestReviewOnWindowsUsesHello(t *testing.T) {
	const webApprovals = "the Approvals page of the web UI (cravv-connect ui)"
	for _, tc := range []struct {
		kind string
		item ipc.ReviewItemView
		want []string
	}{
		{"", askItem, []string{"link-3: accepted; link 3 now lets the other side do tasks-ask."}},
		{"", taskItem, []string{"task-T1: approved by the human; the task is in check_inbox now."}},
		{ipc.KindHelloCancelled, askItem, []string{"did not approve", "still waits", `item "link-3" and decision reject`}},
		{ipc.KindHelloBusy, askItem, []string{"another Windows Hello prompt", "wait a minute before you call review_pending again"}},
		{ipc.KindHelloTooLong, taskItem, []string{"cannot show all of it exactly", "reads it in full", "cravv-connect approvals", webApprovals, "needs their Windows password", "With only a PIN they cannot approve it on this PC yet."}},
		{ipc.KindHelloTooLong, askItem, []string{"cannot show all of it exactly", "cravv-connect link accept 3", webApprovals}},
		{ipc.KindHelloBlocked, askItem, []string{"15 minutes", "cravv-connect link accept 3", webApprovals}},
		{ipc.KindHelloUnavailable, askItem, []string{"not available", "cravv-connect link accept 3", webApprovals}},
	} {
		for _, proto := range reviewProtos {
			t.Run(tc.kind+"/"+tc.item.Kind+"/"+proto, func(t *testing.T) {
				d := newHelloDaemon(t, "windows", helloErrors[tc.kind], tc.item)
				cs, _ := connectWith(t, d.daemonFake, "claude-code", Options{}, nil, proto)
				text, isErr := callTool(t, cs, "review_pending", nil)
				_, codes := d.got()
				if isErr || len(codes) != 0 || !slices.Equal(d.prompts(), []string{tc.item.Item}) {
					t.Fatalf("%q, codes %v, prompts %v", text, codes, d.prompts())
				}
				for _, w := range tc.want {
					if !strings.Contains(text, w) {
						t.Errorf("%q does not say %q", text, w)
					}
				}
				if strings.Contains(text, "code") || strings.Contains(text, "SECRET-TASK") || strings.ContainsRune(text, '\u2014') {
					t.Errorf("%q", text)
				}
			})
		}
	}
}

// A real answer in the form needs no prompt; one that was closed does.
func TestReviewOnWindowsStillUsesTheForm(t *testing.T) {
	for _, proto := range reviewProtos {
		d := newHelloDaemon(t, "windows", nil, askItem)
		h := &human{answer: answering("accept", map[string]any{"decision": "accept"})}
		cs, _ := connectWith(t, d.daemonFake, "claude-code", Options{}, h.opts(), proto)
		callTool(t, cs, "review_pending", nil)
		if decided, _ := d.got(); len(decided) != 1 || len(d.prompts()) != 0 {
			t.Errorf("%s: decided %v, prompts %v", proto, decided, d.prompts())
		}
		h.answer = answering("decline", nil)
		callTool(t, cs, "review_pending", nil)
		if decided, codes := d.got(); len(decided) != 1 || len(codes) != 0 || len(d.prompts()) != 1 {
			t.Errorf("%s: declined: decided %v, codes %v, prompts %v", proto, decided, codes, d.prompts())
		}
	}
}

// Rejecting is free. Accepting is never typed on Windows.
func TestReviewTypedOnWindows(t *testing.T) {
	d := newHelloDaemon(t, "windows", nil, askItem)
	cs, _ := connectWith(t, d.daemonFake, "claude-code", Options{}, nil, "")
	if text, isErr := callTool(t, cs, "review_pending", map[string]any{"item": "link-3", "decision": "accept"}); !isErr || !strings.Contains(text, "Windows Hello prompt") {
		t.Errorf("accept: %q", text)
	}
	// The tool knows no code at all.
	text, isErr := callTool(t, cs, "review_pending", map[string]any{"item": "link-3", "decision": "accept", "code": "1234"})
	if !isErr {
		t.Errorf("a code: %q", text)
	}
	if decided, _ := d.got(); len(decided) != 0 || len(d.prompts()) != 0 {
		t.Fatalf("decided %v, prompts %v", decided, d.prompts())
	}
	if text, isErr := callTool(t, cs, "review_pending", map[string]any{"item": "link-3", "decision": "reject"}); isErr || !strings.Contains(text, "link-3: rejected") {
		t.Fatalf("%q", text)
	}
}

// On the other systems nothing changes: no new call, the same description.
func TestReviewElsewhereNeverCallsHello(t *testing.T) {
	const want = "Ask your human to decide link requests and tasks waiting on tasks-ask links: one form each. " +
		"If the form cannot be shown, the human gets a 4-digit code in a desktop notification; when they type " +
		"\"accept <code>\" or \"reject\", call review_pending again with item, decision and code. You never see the code."
	describe := func(cs *mcp.ClientSession) string {
		tools, err := cs.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range tools.Tools {
			if tool.Name == "review_pending" {
				return tool.Description
			}
		}
		return ""
	}
	for _, goos := range []string{"darwin", "linux"} {
		d := newHelloDaemon(t, goos, nil, askItem)
		cs, _ := connectWith(t, d.daemonFake, "claude-code", Options{}, nil, "")
		text, _ := callTool(t, cs, "review_pending", nil)
		if _, codes := d.got(); len(codes) != 1 || len(d.prompts()) != 0 || !strings.Contains(text, "4-digit code") {
			t.Errorf("%s: codes %v, prompts %v, %q", goos, codes, d.prompts(), text)
		}
		if got := describe(cs); got != want {
			t.Errorf("%s: description %q", goos, got)
		}
	}
	d := newHelloDaemon(t, "windows", nil)
	cs, _ := connectWith(t, d.daemonFake, "claude-code", Options{}, nil, "")
	if got := describe(cs); !strings.Contains(got, "Windows Hello") || strings.Contains(got, "code") {
		t.Errorf("windows: description %q", got)
	}
	if got := cs.InitializeResult().Instructions; !strings.Contains(got, "Windows Hello") || strings.Contains(got, "code>") || strings.Contains(got, "4-digit") {
		t.Errorf("windows: instructions %q", got)
	}
}

// The daemon learns at share time, and again when the chat takes its session
// back, that there is no listener command. Nothing is sent when there is one.
func TestShareSaysWhenThereIsNoListener(t *testing.T) {
	for _, tc := range []struct {
		goos, prog string
		none       bool
	}{
		{"windows", `C:\Users\$a\cravv-connect.exe`, true},
		{"windows", `C:\my tools\cravv-connect.exe`, false},
		{"windows", "cravv-connect", false},
		{"darwin", "/opt/my tools/cravv-connect", false},
	} {
		s := &Session{goos: tc.goos, listenerProgram: tc.prog, wakeDir: "/h/wake"}
		if tc.goos == "windows" {
			s.wakeDir = `C:\h\wake`
		}
		if got := s.NoListener(); got != tc.none {
			t.Errorf("%+v: %v", tc, got)
		}
	}
	if b, _ := json.Marshal(ipc.SessionShareParams{Name: "a", AgentSession: "c"}); string(b) != `{"name":"a","agent_session":"c"}` {
		t.Errorf("share with a listener sends %s", b)
	}
	d := newDaemonFake(t)
	var shared, back ipc.SessionShareParams
	d.handle(ipc.MethodSessionShare, ipc.GateSession, func(_ *ipc.ConnState, raw json.RawMessage) (any, error) {
		return ipc.ShareResult{WakeToken: "W", ReattachToken: "R"}, json.Unmarshal(raw, &shared)
	})
	d.handle(ipc.MethodSessionReattach, ipc.GateSession, func(_ *ipc.ConnState, raw json.RawMessage) (any, error) {
		return ipc.SharedSessionView{}, json.Unmarshal(raw, &back)
	})
	d.handle(ipc.MethodLinks, ipc.GateSession, func(*ipc.ConnState, json.RawMessage) (any, error) { return ipc.LinksResult{}, nil })
	d.start()
	cs, sess := connectWith(t, d, "claude-code", Options{WakeDir: t.TempDir(), ListenerProgram: `C:\Users\$a\cravv-connect.exe`, GOOS: "windows"}, nil, "")
	callTool(t, cs, "session_share", map[string]any{"name": "lead"})
	c, err := sess.Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	sess.drop(c)
	callTool(t, cs, "links", nil)
	if !shared.NoListener || !back.NoListener {
		t.Errorf("share %+v, reattach %+v", shared, back)
	}
}

// Three cancelled prompts block Windows Hello everywhere for 15 minutes, so
// one review_pending call must not go on after the person said no.
func TestReviewOnWindowsStopsAfterANo(t *testing.T) {
	a, b, c := askItem, autoItem, taskItem
	for _, tc := range []struct {
		name    string
		errs    map[string]error
		prompts []string
		rest    string
	}{
		{"cancelled first", map[string]error{a.Item: helloErrors[ipc.KindHelloCancelled]}, []string{a.Item}, "2 more items wait (link-4, task-T1); ask the human before calling review_pending again."},
		{"busy first", map[string]error{a.Item: helloErrors[ipc.KindHelloBusy]}, []string{a.Item}, "2 more items wait (link-4, task-T1); ask the human before calling review_pending again."},
		{"blocked first", map[string]error{a.Item: helloErrors[ipc.KindHelloBlocked]}, []string{a.Item}, "2 more items wait (link-4, task-T1); ask the human before calling review_pending again."},
		{"approved, then cancelled", map[string]error{b.Item: helloErrors[ipc.KindHelloCancelled]}, []string{a.Item, b.Item}, "1 more item waits (task-T1); ask the human before calling review_pending again."},
		{"too long, then approved", map[string]error{a.Item: helloErrors[ipc.KindHelloTooLong]}, []string{a.Item, b.Item, c.Item}, ""},
		{"cancelled last", map[string]error{c.Item: helloErrors[ipc.KindHelloCancelled]}, []string{a.Item, b.Item, c.Item}, ""},
	} {
		for _, proto := range reviewProtos {
			for _, forms := range []bool{false, true} { // forms that the person closes
				t.Run(fmt.Sprintf("%s/%s/forms %v", tc.name, proto, forms), func(t *testing.T) {
					d := newHelloDaemon(t, "windows", nil, a, b, c)
					d.errs = tc.errs
					var copts *mcp.ClientOptions
					if forms {
						copts = (&human{answer: answering("decline", nil)}).opts()
					}
					cs, _ := connectWith(t, d.daemonFake, "claude-code", Options{}, copts, proto)
					text, isErr := callTool(t, cs, "review_pending", nil)
					if isErr || !slices.Equal(d.prompts(), tc.prompts) {
						t.Fatalf("prompts %v, want %v\n%s", d.prompts(), tc.prompts, text)
					}
					if tc.rest == "" && strings.Contains(text, "more item") || !strings.HasSuffix(text, tc.rest) {
						t.Errorf("%s", text)
					}
				})
			}
		}
	}
}

// What the person answered in forms is applied before any prompt, whatever
// comes of that.
func TestReviewOnWindowsAppliesAnswersFirst(t *testing.T) {
	for _, proto := range reviewProtos {
		t.Run(proto, func(t *testing.T) {
			d := newHelloDaemon(t, "windows", helloErrors[ipc.KindHelloCancelled], askItem, autoItem, taskItem)
			h := &human{answer: func(p *mcp.ElicitParams) (*mcp.ElicitResult, error) {
				if strings.Contains(p.Message, "sent a task") {
					return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "reject"}}, nil
				}
				return &mcp.ElicitResult{Action: "decline"}, nil
			}}
			cs, _ := connectWith(t, d.daemonFake, "claude-code", Options{}, h.opts(), proto)
			text, _ := callTool(t, cs, "review_pending", nil)
			decided, _ := d.got()
			d.hmu.Lock()
			defer d.hmu.Unlock()
			if len(decided) != 1 || decided[0].Item != "task-T1" || !slices.Equal(d.order, []string{"link-3 after 1 answers"}) ||
				!strings.Contains(text, "task-T1: rejected") || !strings.HasSuffix(text, "1 more item waits (link-4); ask the human before calling review_pending again.") {
				t.Fatalf("decided %+v, prompts %v\n%s", decided, d.order, text)
			}
		})
	}
}

// The daemon puts items the person cancelled last. Prompts keep that order.
func TestReviewOnWindowsKeepsTheOrder(t *testing.T) {
	for _, proto := range reviewProtos {
		d := newHelloDaemon(t, "windows", nil, taskItem, autoItem, askItem)
		cs, _ := connectWith(t, d.daemonFake, "claude-code", Options{}, (&human{answer: answering("decline", nil)}).opts(), proto)
		callTool(t, cs, "review_pending", nil)
		if got := d.prompts(); !slices.Equal(got, []string{"task-T1", "link-4", "link-3"}) {
			t.Errorf("%s: prompts %v", proto, got)
		}
	}
}
