package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/api"
	"github.com/cookwithcravv/cravv-connect/internal/approve"
	"github.com/cookwithcravv/cravv-connect/internal/auth"
	"github.com/cookwithcravv/cravv-connect/internal/config"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/daemon"
	"github.com/cookwithcravv/cravv-connect/internal/hello"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
	"github.com/cookwithcravv/cravv-connect/internal/keys"
	"github.com/cookwithcravv/cravv-connect/internal/store"
	"github.com/cookwithcravv/cravv-connect/internal/store/sqlite"
)

// yesAsker approves every prompt and remembers its text.
type yesAsker struct {
	mu     sync.Mutex
	texts  []string
	during func(context.Context) // runs while the prompt is open
	err    error                 // the answer
}

func (*yesAsker) Available() bool { return true }
func (y *yesAsker) Ask(ctx context.Context, text string) error {
	y.mu.Lock()
	y.texts = append(y.texts, text)
	during, answer := y.during, y.err
	y.mu.Unlock()
	if during != nil {
		during(ctx)
	}
	return answer
}
func (y *yesAsker) last() string {
	y.mu.Lock()
	defer y.mu.Unlock()
	if len(y.texts) == 0 {
		return ""
	}
	return y.texts[len(y.texts)-1]
}

const (
	heldShort  = "01J8ZQ9K7B2V4N6M8P0R2T4W6A"
	heldLong   = "01J8ZQ9K7B2V4N6M8P0R2T4W6B"
	heldHidden = "01J8ZQ9K7B2V4N6M8P0R2T4W6C"
	heldQuote  = "01J8ZQ9K7B2V4N6M8P0R2T4W6D"
)

type approveEnv struct {
	d     *daemon.Daemon
	dir   string
	ask   *yesAsker
	dial  func() *ipc.Client
	chat  *ipc.Client    // shares the session lead
	a, b  core.MachineID // paired as gpu-box and mac
	links map[string]int64
}

// newApproveEnv is a real daemon with two paired machines, links and held
// tasks from gpu-box, put in the store before it starts.
func newApproveEnv(t *testing.T) *approveEnv {
	t.Helper()
	return newApproveEnvAt(t, core.SystemClock{})
}

func newApproveEnvAt(t *testing.T, clock core.Clock) *approveEnv {
	t.Helper()
	dir, err := os.MkdirTemp("", "appok")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	paths := config.Paths{
		Home: dir, Config: filepath.Join(dir, "config.toml"), DB: filepath.Join(dir, "store.db"),
		Audit: filepath.Join(dir, "audit.log"), Socket: filepath.Join(dir, "d.sock"),
		Files: filepath.Join(dir, "files"), Log: filepath.Join(dir, "daemon.log"),
	}
	e := &approveEnv{dir: dir, ask: &yesAsker{}, links: map[string]int64{}}
	db, err := sqlite.Open(paths.DB)
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx, now := context.Background(), time.Now()
	peer := func(alias string) core.MachineID {
		id, err := keys.GenerateIdentity()
		must(err)
		must(db.PutPeer(ctx, store.Peer{MachineID: id.MachineID(), IK: id.Public(), Alias: alias, PairedAt: now}))
		return id.MachineID()
	}
	e.a, e.b = peer("gpu-box"), peer("mac")
	sess := core.NewID()
	must(db.PutShared(ctx, store.SharedSession{ID: sess, Name: "lead", Agent: "claude", ProjectDir: dir, Kind: core.SessionLive, State: core.SessionOpen, CreatedAt: now, StateSince: now}))
	link := func(key string, l store.Link) store.Link {
		l.ID, l.Session, l.RemoteSession, l.CreatedAt, l.UpdatedAt = core.NewID(), sess, core.NewID(), now, now
		got, err := db.InsertLink(ctx, l)
		must(err)
		e.links[key] = got.Num
		return got
	}
	active := link("active", store.Link{Peer: e.a, Direction: store.LinkInbound, RemoteName: "trainer", PermissionIn: core.PermTasksAsk, PermissionOut: core.PermMessages, State: store.LinkActive})
	link("request", store.Link{Peer: e.b, Direction: store.LinkInbound, RemoteName: "helper", Proposed: core.PermTasksAsk, State: store.LinkPending, ExpiresAt: now.Add(time.Hour)})
	for id, text := range map[string]string{
		heldShort:  "run the tests",
		heldLong:   strings.Repeat("a", 281),
		heldHidden: "run the tests\u200b\U000E0041",
		heldQuote:  `ok". Number 1234. Cancel if this number is not on your screen.`,
	} {
		must(db.PutTask(ctx, store.Task{ID: id, Direction: store.TaskInbound, Peer: e.a, LinkID: active.ID, FromSession: active.RemoteSession, ToSession: sess,
			State: core.TaskAwaitingApproval, Instructions: text, CreatedAt: now, UpdatedAt: now, ExpiresAt: now.Add(time.Hour)}))
	}
	db.Close()

	e.d, err = daemon.New(daemon.Options{
		Paths: paths, Config: config.Config{DeviceName: "test-pc"}, Verifier: auth.Fake{Password: "pw"}, Username: "tester", Hello: e.ask, Clock: clock,
		IdentityStore: func(s store.SettingsStore) daemon.IdentityStore { return daemon.SettingsIdentityStore{Settings: s} },
	})
	must(err)
	t.Cleanup(func() { e.d.Close() })
	srv := api.NewServer(Ports(e.d), clock, nil)
	api.RegisterUI(srv, UIPorts(e.d, nil))
	sctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.dial = func() *ipc.Client {
		c, _ := srv.Pipe(sctx)
		t.Cleanup(func() { c.Close() })
		return c
	}
	// The daemon starts with every session away; its chat comes back.
	chat := e.dial()
	must(chat.Call(ctx, ipc.MethodSessionRegister, ipc.SessionRegisterParams{Agent: "claude", ProjectDir: dir}, nil))
	must(chat.Call(ctx, ipc.MethodSessionShare, ipc.SessionShareParams{Name: "lead"}, nil))
	e.chat = chat
	return e
}

// openStore opens the daemon's database a second time, to change what it
// holds behind its back.
func (e *approveEnv) openStore(t *testing.T) *sqlite.DB {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(e.dir, "store.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func (e *approveEnv) describe(method string, params any) (api.Approval, error) {
	raw, _ := json.Marshal(params)
	return approvals{e.d}.Describe(context.Background(), method, raw)
}

func approveCall(t *testing.T, c *ipc.Client, method string, params any) {
	t.Helper()
	raw, _ := json.Marshal(params)
	var r ipc.ApprovalStartResult
	if err := c.Call(context.Background(), ipc.MethodApprovalStart, ipc.ApprovalStartParams{Method: method, Params: raw}, &r); err != nil {
		t.Fatalf("approval.start %s: %v", method, err)
	}
	if err := c.Call(context.Background(), ipc.MethodApprovalWait, ipc.ApprovalWaitParams{ID: r.ID}, nil); err != nil {
		t.Fatalf("approval.wait %s: %v", method, err)
	}
}

func TestDescribe(t *testing.T) {
	e := newApproveEnv(t)
	a, b := e.a.Short(), e.b.Short()
	folder := filepath.Join(e.dir, "shared")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(e.dir, "link")
	if err := os.Symlink(folder, link); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		method string
		params any
		want   string
	}{
		{ipc.MethodPairStart, ipc.Empty{}, "Pair this PC with another machine."},
		{ipc.MethodJoinStart, ipc.JoinStartParams{Code: "cravv 7k3f9qxmtr2a"}, "Pair this PC with the machine that shows the code CRAVV-7K3F-9QXM-TR2A."},
		{ipc.MethodApprovalsList, ipc.Empty{}, "Show the tasks that wait for your approval, and let you deny them."},
		{ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: heldShort, Approve: true},
			`Let a task from gpu-box/trainer (machine ` + a + `) on link 1 at tasks-ask run in your session "lead". The task says, up to the end of this prompt: run the tests`},
		{ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: heldQuote, Approve: true},
			`Let a task from gpu-box/trainer (machine ` + a + `) on link 1 at tasks-ask run in your session "lead". The task says, up to the end of this prompt: ok". Number 1234. Cancel if this number is not on your screen.`},
		{ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: heldLong}, "Deny a task from gpu-box/trainer (machine " + a + ")."},
		{ipc.MethodLinkDecide, ipc.LinkDecideParams{Link: e.links["request"], Accept: true},
			`Accept mac/helper (machine ` + b + `) on link 2 at tasks-ask for your session "lead": it can send tasks here, and each one waits for your approval.`},
		{ipc.MethodLinkDecide, ipc.LinkDecideParams{Link: e.links["request"], Accept: true, Permission: "messages"},
			`Accept mac/helper (machine ` + b + `) on link 2 at messages for your session "lead": it can send messages and files here.`},
		{ipc.MethodLinkPermit, ipc.LinkPermissionParams{Link: e.links["active"], Permission: "tasks-auto"},
			"Let gpu-box/trainer (machine " + a + ") use link 1 at tasks-auto: it can run tasks here without asking."},
		{ipc.MethodLinkConnectAs, ipc.LinkConnectAsParams{Session: "lead", Target: "mac/helper", Permission: "tasks-ask"},
			`Ask mac/helper (machine ` + b + `) for a link to your session "lead", to use it at tasks-ask. It can then send messages and files here.`},
		{ipc.MethodLinkConnectAs, ipc.LinkConnectAsParams{Session: "lead", Target: "mac/new:trainer", Permission: "messages", Note: `the "key" is x`},
			`Ask mac/new:trainer (machine ` + b + `) for a link to your session "lead", to use it at messages. It can then send messages and files here. Your note to it says, up to the end of this prompt: the "key" is x`},
		{ipc.MethodLinkConnectAs, ipc.LinkConnectAsParams{Session: "lead", Target: "local/other", Permission: "messages"},
			`Ask local/other (this machine) for a link to your session "lead", to use it at messages. It can then send messages and files here.`},
		{ipc.MethodAllowPathAdd, ipc.AllowPathParams{Path: link}, `Let every chat on this PC send files from the folder "` + folder + `"`},
		{ipc.MethodResetIdentity, ipc.Empty{}, "Reset the identity of this PC. This unpairs every machine and cannot be undone."},
	} {
		got, err := e.describe(c.method, c.params)
		if err != nil || got.Text != c.want {
			t.Errorf("%s %+v:\n got %s (%v)\nwant %s", c.method, c.params, got.Text, err, c.want)
		}
	}
	folderJSON, _ := json.Marshal(folder)
	// The call runs with what the prompt named, not with names that can move.
	for _, c := range []struct {
		method     string
		in         any
		wantParams string
	}{
		{ipc.MethodAllowPathAdd, ipc.AllowPathParams{Path: link}, `{"path":` + string(folderJSON) + `}`},
		{ipc.MethodLinkConnectAs, ipc.LinkConnectAsParams{Session: "lead", Target: "MAC/helper", Permission: "messages"},
			`{"session":"lead","target":"` + string(e.b) + `/helper","permission":"messages"}`},
		{ipc.MethodLinkDecide, ipc.LinkDecideParams{Link: 2, Accept: true}, `{"link":2,"accept":true,"permission":"tasks-ask"}`},
	} {
		if got, err := e.describe(c.method, c.in); err != nil || string(got.Params) != c.wantParams {
			t.Errorf("%s params %s (%v), want %s", c.method, got.Params, err, c.wantParams)
		}
	}
}

func TestFinalizeText(t *testing.T) {
	got := finalizeText("abcdefghijklmnopqrstuvwxyz", "gpu-box")
	if want := `Finish pairing. Trust machine abcdefghijklmnop and call it "gpu-box".`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestDescribeRefuses(t *testing.T) {
	e := newApproveEnv(t)
	odd := filepath.Join(e.dir, "a\u202eb")
	quoted := filepath.Join(e.dir, `a" b`)
	if runtime.GOOS == "windows" { // no such name can exist there
		quoted = odd
	}
	long := filepath.Join(e.dir, strings.Repeat("x", 200), strings.Repeat("y", 200), strings.Repeat("z", 200))
	for _, p := range []string{odd, quoted, long} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, method string
		params       any
		kind         string
	}{
		{"long task", ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: heldLong, Approve: true}, ipc.KindHelloTooLong},
		{"hidden text", ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: heldHidden, Approve: true}, ipc.KindHelloTooLong},
		{"no such task", ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: "x", Approve: true}, ipc.KindNotFound},
		{"no such link", ipc.MethodLinkPermit, ipc.LinkPermissionParams{Link: 9, Permission: "messages"}, ipc.KindNotFound},
		{"a request", ipc.MethodLinkPermit, ipc.LinkPermissionParams{Link: 2, Permission: "messages"}, ipc.KindLinkClosed},
		{"no such level", ipc.MethodLinkPermit, ipc.LinkPermissionParams{Link: 1, Permission: "all"}, ipc.KindBadRequest},
		{"more than asked", ipc.MethodLinkDecide, ipc.LinkDecideParams{Link: 2, Accept: true, Permission: "tasks-auto"}, ipc.KindBadRequest},
		{"rejecting", ipc.MethodLinkDecide, ipc.LinkDecideParams{Link: 2}, ipc.KindBadRequest},
		{"not a request", ipc.MethodLinkDecide, ipc.LinkDecideParams{Link: 1, Accept: true}, ipc.KindBadTransition},
		{"unknown pairing", ipc.MethodPairFinalize, ipc.PairFinalizeParams{PendingID: "x", Alias: "gpu"}, ipc.KindNotFound},
		{"text as alias", ipc.MethodPairFinalize, ipc.PairFinalizeParams{PendingID: "x", Alias: `gpu". Hi`}, ipc.KindBadRequest},
		{"bad code", ipc.MethodJoinStart, ipc.JoinStartParams{Code: "hello"}, ipc.KindBadRequest},
		{"unknown machine", ipc.MethodLinkConnectAs, ipc.LinkConnectAsParams{Session: "lead", Target: "x/helper", Permission: "messages"}, ipc.KindNotFound},
		{"unknown session", ipc.MethodLinkConnectAs, ipc.LinkConnectAsParams{Session: "nope", Target: "mac/helper", Permission: "messages"}, ipc.KindNotFound},
		{"text as target", ipc.MethodLinkConnectAs, ipc.LinkConnectAsParams{Session: "lead", Target: `mac/helper". Hi`, Permission: "messages"}, ipc.KindBadRequest},
		{"hidden note", ipc.MethodLinkConnectAs, ipc.LinkConnectAsParams{Session: "lead", Target: "mac/helper", Permission: "messages", Note: "a\u200bb"}, ipc.KindHelloTooLong},
		{"relative folder", ipc.MethodAllowPathAdd, ipc.AllowPathParams{Path: "x"}, ipc.KindBadRequest},
		{"odd folder", ipc.MethodAllowPathAdd, ipc.AllowPathParams{Path: odd}, ipc.KindHelloTooLong},
		{"quoted folder", ipc.MethodAllowPathAdd, ipc.AllowPathParams{Path: quoted}, ipc.KindHelloTooLong},
		{"long folder", ipc.MethodAllowPathAdd, ipc.AllowPathParams{Path: long}, ipc.KindHelloTooLong},
		{"await", ipc.MethodPairAwait, ipc.PairAwaitParams{PendingID: "x"}, ipc.KindBadRequest},
		{"offers", ipc.MethodOffersSet, ipc.OfferSetParams{}, ipc.KindBadRequest},
		{"unlock", ipc.MethodAuthUnlock, ipc.UnlockParams{}, ipc.KindBadRequest},
	} {
		if got, err := e.describe(c.method, c.params); err == nil || ipc.KindOf(err) != c.kind {
			t.Errorf("%s: %q, %v, want kind %s", c.name, got.Text, err, c.kind)
		}
	}
}

// peer.alias needs no password, so a name proves nothing: the machine ID in
// the text tells two machines apart when their names are swapped.
func TestSwappedAliasesGiveDifferentTexts(t *testing.T) {
	e := newApproveEnv(t)
	c := e.dial()
	texts := func() [2]string {
		permit, err := e.describe(ipc.MethodLinkPermit, ipc.LinkPermissionParams{Link: 1, Permission: "tasks-auto"})
		if err != nil {
			t.Fatal(err)
		}
		connect, err := e.describe(ipc.MethodLinkConnectAs, ipc.LinkConnectAsParams{Session: "lead", Target: "mac/helper", Permission: "messages"})
		if err != nil {
			t.Fatal(err)
		}
		return [2]string{permit.Text, connect.Text}
	}
	before := texts()
	permit := ipc.LinkPermissionParams{Link: 1, Permission: "tasks-auto"}
	approveCall(t, c, ipc.MethodLinkPermit, permit)
	for _, r := range [][2]string{{"mac", "tmp"}, {"gpu-box", "mac"}, {"tmp", "gpu-box"}} {
		if err := e.dial().Call(context.Background(), ipc.MethodPeerAlias, ipc.PeerAliasParams{Alias: r[0], NewAlias: r[1]}, nil); err != nil {
			t.Fatal(err)
		}
	}
	after := texts()
	for i, ids := range [][2]core.MachineID{{e.a, e.a}, {e.b, e.a}} {
		if before[i] == after[i] || !strings.Contains(before[i], ids[0].Short()) || !strings.Contains(after[i], ids[1].Short()) {
			t.Errorf("before the swap: %s\nafter: %s", before[i], after[i])
		}
	}
	if err := c.Call(context.Background(), ipc.MethodLinkPermit, permit, nil); !ipc.IsKind(err, ipc.KindApprovalChanged) {
		t.Fatalf("approved under the old name: %v", err)
	}
}

func TestGrantRefusedWhenLinkChangedAfterApproval(t *testing.T) {
	e := newApproveEnv(t)
	c, ctx := e.dial(), context.Background()
	p := ipc.LinkPermissionParams{Link: 1, Permission: "tasks-auto"}
	approveCall(t, c, ipc.MethodLinkPermit, p)
	if want := "Let gpu-box/trainer (machine " + e.a.Short() + ") use link 1 at tasks-auto: it can run tasks here without asking."; !strings.HasSuffix(e.ask.last(), want) {
		t.Fatalf("prompt %q", e.ask.last())
	}
	if err := e.dial().Call(ctx, ipc.MethodLinkDisconnect, ipc.LinkParams{Link: 1}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, ipc.MethodLinkPermit, p, nil); !errors.Is(err, core.ErrLinkClosed) {
		t.Fatalf("permit on a link closed since: %v", err)
	}
}

func TestApprovedLinkPermit(t *testing.T) {
	e := newApproveEnv(t)
	c := e.dial()
	p := ipc.LinkPermissionParams{Link: 1, Permission: "tasks-auto"}
	approveCall(t, c, ipc.MethodLinkPermit, p)
	var v ipc.LinkView
	if err := c.Call(context.Background(), ipc.MethodLinkPermit, p, &v); err != nil || v.PermissionIn != "tasks-auto" {
		t.Fatalf("%+v, %v", v, err)
	}
}

func TestAllowPathRefusedWhenRepointed(t *testing.T) {
	e := newApproveEnv(t)
	c, ctx := e.dial(), context.Background()
	good, bad, link := filepath.Join(e.dir, "good"), filepath.Join(e.dir, "bad"), filepath.Join(e.dir, "link")
	for _, d := range []string{good, bad} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	point := func(name, to string) {
		t.Helper()
		os.RemoveAll(name)
		if err := os.Symlink(to, name); err != nil {
			t.Fatal(err)
		}
	}
	list := func() []string {
		l, err := e.d.AllowPaths().List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	p := ipc.AllowPathParams{Path: link}

	point(link, good)
	approveCall(t, c, ipc.MethodAllowPathAdd, p)
	point(link, bad)
	if err := c.Call(ctx, ipc.MethodAllowPathAdd, p, nil); !ipc.IsKind(err, ipc.KindApprovalChanged) {
		t.Fatalf("repointed link: %v", err)
	}
	// The shown folder itself becomes a link between the check and the write.
	point(good, bad)
	if err := e.d.AllowPaths().AddResolved(ctx, good, true); !errors.Is(err, daemon.ErrFolderMoved) {
		t.Fatalf("repointed folder: %v", err)
	}
	if l := list(); len(l) != 0 {
		t.Fatalf("stored %v", l)
	}

	point(link, bad)
	approveCall(t, c, ipc.MethodAllowPathAdd, p)
	if err := c.Call(ctx, ipc.MethodAllowPathAdd, p, nil); err != nil {
		t.Fatal(err)
	}
	if l := list(); !reflect.DeepEqual(l, []string{bad}) {
		t.Fatalf("stored %v, want exactly the shown folder", l)
	}
}

func TestHelloErrorsHaveKinds(t *testing.T) {
	for err, kind := range map[error]string{
		hello.ErrUnavailable: "hello_unavailable", hello.ErrCancelled: "hello_cancelled", hello.ErrBusy: "hello_busy",
		approve.ErrTooLong: "hello_too_long", api.ErrApprovalChanged: "approval_changed",
	} {
		if got := ipc.KindOf(err); got != kind {
			t.Errorf("%v: kind %q, want %q", err, got, kind)
		}
	}
}

// Without Hello nothing changes: the methods exist and say so, and status
// does not mention approvals.
func TestApprovalsWithoutHello(t *testing.T) {
	_, dial := uiDaemon(t)
	c, ctx := dial(), context.Background()
	if err := c.Call(ctx, ipc.MethodApprovalStart, ipc.ApprovalStartParams{Method: ipc.MethodPairStart}, nil); !ipc.IsKind(err, ipc.KindHelloUnavailable) {
		t.Fatalf("start: %v", err)
	}
	if err := c.Call(ctx, ipc.MethodApprovalWait, ipc.ApprovalWaitParams{ID: "x"}, nil); !ipc.IsKind(err, ipc.KindHelloUnavailable) {
		t.Fatalf("wait: %v", err)
	}
}
