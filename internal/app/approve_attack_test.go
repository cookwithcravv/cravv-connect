package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/audit"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

func shareAs(t *testing.T, c *ipc.Client, dir, name string) {
	t.Helper()
	for _, call := range []struct {
		m string
		p any
	}{
		{ipc.MethodSessionRegister, ipc.SessionRegisterParams{Agent: "codex", ProjectDir: dir}},
		{ipc.MethodSessionShare, ipc.SessionShareParams{Name: name, Visibility: "all-peers"}},
	} {
		if err := c.Call(context.Background(), call.m, call.p, nil); err != nil {
			t.Fatal(err)
		}
	}
}

// A session's name can pass to another chat after the approval.
func TestConnectAsIsForTheSessionThatWasApproved(t *testing.T) {
	e := newApproveEnv(t)
	c, ctx := e.dial(), context.Background()
	shareAs(t, e.dial(), e.dir, "other")
	p := ipc.LinkConnectAsParams{Session: "lead", Target: "local/other", Permission: "messages"}

	approveCall(t, c, ipc.MethodLinkConnectAs, p)
	var v ipc.LinkView
	if err := c.Call(ctx, ipc.MethodLinkConnectAs, p, &v); err != nil || v.Session != "lead" {
		t.Fatalf("approved: %+v, %v", v, err)
	}

	approveCall(t, c, ipc.MethodLinkConnectAs, p)
	if err := e.dial().Call(ctx, ipc.MethodSessionsClose, ipc.SessionNameParams{Name: "lead"}, nil); err != nil {
		t.Fatal(err)
	}
	shareAs(t, e.dial(), e.dir, "lead")
	if err := c.Call(ctx, ipc.MethodLinkConnectAs, p, &v); !ipc.IsKind(err, ipc.KindApprovalChanged) {
		t.Fatalf("another chat called lead: %+v, %v", v, err)
	}
}

func (e *approveEnv) mustCall(t *testing.T, c *ipc.Client, method string, params any) {
	t.Helper()
	if err := c.Call(context.Background(), method, params, nil); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
}

// The kill switch ends what was approved before it.
func TestKillEndsApprovals(t *testing.T) {
	e := newApproveEnv(t)
	c, other, ctx := e.dial(), e.dial(), context.Background()

	// Nothing to resume: nothing to approve.
	if a, err := e.describe(ipc.MethodResume, ipc.Empty{}); !ipc.IsKind(err, ipc.KindBadTransition) {
		t.Errorf("resume while not killed: %q, %v", a.Text, err)
	}

	folder := ipc.AllowPathParams{Path: e.dir}
	approveCall(t, c, ipc.MethodAllowPathAdd, folder)
	approveCall(t, c, ipc.MethodApprovalsList, ipc.Empty{})
	e.mustCall(t, c, ipc.MethodApprovalsList, nil)
	e.mustCall(t, other, ipc.MethodKill, nil)
	e.mustCall(t, other, ipc.MethodAuthUnlock, ipc.UnlockParams{Password: "pw"})
	e.mustCall(t, other, ipc.MethodResume, nil)
	if err := c.Call(ctx, ipc.MethodAllowPathAdd, folder, nil); !ipc.IsKind(err, ipc.KindApprovalChanged) {
		t.Errorf("a grant from before the kill: %v", err)
	}
	if err := c.Call(ctx, ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: heldShort}, nil); !ipc.IsKind(err, ipc.KindAuthRequired) {
		t.Errorf("a follow-up from before the kill: %v", err)
	}

	// Killed again after a resume was approved.
	e.mustCall(t, other, ipc.MethodKill, nil)
	approveCall(t, c, ipc.MethodResume, ipc.Empty{})
	e.mustCall(t, other, ipc.MethodKill, nil)
	if err := c.Call(ctx, ipc.MethodResume, nil, nil); !ipc.IsKind(err, ipc.KindApprovalChanged) {
		t.Errorf("resume approved before the last kill: %v", err)
	}
	if !e.d.Kill().Killed() {
		t.Error("the kill was undone")
	}
	approveCall(t, c, ipc.MethodResume, ipc.Empty{})
	e.mustCall(t, c, ipc.MethodResume, nil)
}

// The number and the warning come first, and what others wrote comes last.
func TestPromptOrder(t *testing.T) {
	e := newApproveEnv(t)
	approveCall(t, e.dial(), ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: heldShort, Approve: true})
	got := e.ask.last()
	const head = "Number "
	if !strings.HasPrefix(got, head) || !strings.HasPrefix(got[len(head)+4:], ". Cancel if this number is not on your screen. Let your session ") {
		t.Errorf("prompt starts %q", got)
	}
	if !strings.HasSuffix(got, `The task says: "run the tests"`) {
		t.Errorf("prompt ends %q", got)
	}
}

func TestQuotesCannotBeClosed(t *testing.T) {
	for _, q := range []string{`"`, "\u201c", "\u201d", "\u201e", "\u201f", "\uff02", "\u2033", "\u2036", "\u02ba", "\u02dd", "\u05f4", "\u275d", "\u275e", "\u301e", "''", "\u2019\u2019", "``", "\u00b4\u00b4", "\u2032\u2032", "\u00bb", "\uff07\uff07", "' '"} {
		got, err := quoteText("ok" + q + " Number 1.")
		if err != nil {
			continue
		}
		if in := got[1 : len(got)-1]; strings.Contains(in, "''") || strings.ContainsFunc(in, func(r rune) bool { return r != '\'' && isQuote(r) }) || strings.Contains(in, "' '") {
			t.Errorf("%q shows as %s", q, got)
		}
	}
}

func TestDescribeRefusesFoldersThatMislead(t *testing.T) {
	e := newApproveEnv(t)
	for _, name := range []string{"a\u201d b", "a\uff02b", "a''b", "a\u00bbb", "a  b"} {
		p := filepath.Join(e.dir, name)
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if a, err := e.describe(ipc.MethodAllowPathAdd, ipc.AllowPathParams{Path: p}); !ipc.IsKind(err, ipc.KindHelloTooLong) {
			t.Errorf("%q: %q, %v", name, a.Text, err)
		}
	}
}

// Nobody should be asked about a call that must fail.
func TestDescribeRefusesWhatMustFail(t *testing.T) {
	e := newApproveEnv(t)
	for _, alias := range []string{"local", "mac"} {
		if a, err := e.describe(ipc.MethodPairFinalize, ipc.PairFinalizeParams{PendingID: "x", Alias: alias}); !ipc.IsKind(err, ipc.KindBadRequest) {
			t.Errorf("alias %s: %q, %v", alias, a.Text, err)
		}
	}
	if a, err := e.describe(ipc.MethodLinkConnectAs, ipc.LinkConnectAsParams{Session: "lead", Target: "local/lead", Permission: "messages"}); !ipc.IsKind(err, ipc.KindBadRequest) {
		t.Errorf("self link: %q, %v", a.Text, err)
	}
	// The held task stays, but its link allows messages only by now.
	db := e.openStore(t)
	links, err := db.ListLinks(context.Background(), store.LinkFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range links {
		if l.Num == 1 {
			if _, err := db.UpdateLink(context.Background(), l.Peer, l.ID, func(x *store.Link) error { x.PermissionIn = core.PermMessages; return nil }); err != nil {
				t.Fatal(err)
			}
		}
	}
	if a, err := e.describe(ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: heldShort, Approve: true}); !ipc.IsKind(err, ipc.KindNotPermitted) {
		t.Errorf("task on a messages link: %q, %v", a.Text, err)
	}
}

func TestTaskFilesAreShownOrNamedAsHidden(t *testing.T) {
	e := newApproveEnv(t)
	db := e.openStore(t)
	for _, c := range []struct {
		files []core.FileRef
		want  string
	}{
		{[]core.FileRef{{FileID: "F1", Name: "a.txt", Size: 812}, {FileID: "F2", Name: `b" c`, Size: 3}},
			`It comes with 2 files. The task says: "run it". Its files: "a.txt" (812 bytes), "b' c" (3 bytes)`},
		{[]core.FileRef{{FileID: "F1", Name: strings.Repeat("n", 600), Size: 1}},
			`It comes with 1 file, not shown here. The task says: "run it"`},
		{[]core.FileRef{{FileID: "F1", Name: "a\u202etxt", Size: 1}},
			`It comes with 1 file, not shown here. The task says: "run it"`},
	} {
		ctx := context.Background()
		task, err := db.GetTask(ctx, e.a, heldShort)
		if err != nil {
			t.Fatal(err)
		}
		task.Instructions, task.Files = "run it", c.files
		if err := db.PutTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		a, err := e.describe(ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: heldShort, Approve: true})
		if err != nil || !strings.HasSuffix(a.Text, c.want) {
			t.Errorf("got %s, %v\nwant ... %s", a.Text, err, c.want)
		}
	}
}

func TestHelloIsAuditedAsHello(t *testing.T) {
	e := newApproveEnv(t)
	hello, pw := e.dial(), e.dial()
	up, down := ipc.LinkPermissionParams{Link: 1, Permission: "tasks-auto"}, ipc.LinkPermissionParams{Link: 1, Permission: "messages"}
	approveCall(t, hello, ipc.MethodLinkPermit, up)
	e.mustCall(t, hello, ipc.MethodLinkPermit, up)
	e.mustCall(t, pw, ipc.MethodAuthUnlock, ipc.UnlockParams{Password: "pw"})
	e.mustCall(t, pw, ipc.MethodLinkPermit, down)
	accept := ipc.LinkDecideParams{Link: 2, Accept: true}
	approveCall(t, hello, ipc.MethodLinkDecide, accept)
	e.mustCall(t, hello, ipc.MethodLinkDecide, accept)
	evs, err := audit.ReadEvents(e.d.AuditPath(), 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ev := range evs {
		if a, ok := ev.Detail["authority"].(string); ok {
			got = append(got, a)
		}
	}
	if b, _ := json.Marshal(got); string(b) != `["hello","password","hello"]` {
		t.Fatalf("authorities %s", b)
	}
}

// Two tasks can show the same text. The approval is for one of them.
func TestApprovalIsForTheExactTask(t *testing.T) {
	e := newApproveEnv(t)
	c, db, ctx := e.dial(), e.openStore(t), context.Background()
	p := ipc.ApprovalsDecideParams{TaskID: heldShort, Approve: true}
	approveCall(t, c, ipc.MethodApprovalsDecide, p)
	task, err := db.GetTask(ctx, e.a, heldShort)
	if err != nil {
		t.Fatal(err)
	}
	task.Instructions = "run the tests" // shown the same, with other spaces
	if err := db.PutTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := c.Call(ctx, ipc.MethodApprovalsDecide, p, nil); !ipc.IsKind(err, ipc.KindApprovalChanged) {
		t.Fatalf("a changed task: %v", err)
	}
}
