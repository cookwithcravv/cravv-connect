package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/approve"
	"github.com/cookwithcravv/cravv-connect/internal/audit"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/daemon"
	"github.com/cookwithcravv/cravv-connect/internal/hello"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

func (e *approveEnv) reviewHello(c *ipc.Client, item string) (ipc.ReviewDecideResult, error) {
	var res ipc.ReviewDecideResult
	err := c.Call(context.Background(), ipc.MethodReviewHello, ipc.ReviewItemParams{Item: item}, &res)
	return res, err
}

func (e *approveEnv) prompts() int {
	e.ask.mu.Lock()
	defer e.ask.mu.Unlock()
	return len(e.ask.texts)
}

// request stores a pending link request from mac to the session lead.
func (e *approveEnv) request(t *testing.T, l store.Link) store.Link {
	t.Helper()
	ctx, now := context.Background(), time.Now()
	db := e.openStore(t)
	like, err := db.GetLinkByNum(ctx, e.links["request"])
	if err != nil {
		t.Fatal(err)
	}
	l.Peer, l.ID, l.Session, l.RemoteSession, l.RemoteName = e.b, core.NewID(), like.Session, core.NewID(), "helper"
	l.Direction, l.State, l.CreatedAt, l.UpdatedAt, l.ExpiresAt = store.LinkInbound, store.LinkPending, now, now, now.Add(time.Hour)
	if l, err = db.InsertLink(ctx, l); err != nil {
		t.Fatal(err)
	}
	return l
}

func (e *approveEnv) taskState(t *testing.T, id string) core.TaskState {
	t.Helper()
	tk, err := e.openStore(t).GetTask(context.Background(), e.a, id)
	if err != nil {
		t.Fatal(err)
	}
	return tk.State
}

func linkItem(l store.Link) string { return fmt.Sprintf("link-%d", l.Num) }

func TestReviewHelloAcceptsALink(t *testing.T) {
	e := newApproveEnv(t)
	l := e.request(t, store.Link{Proposed: core.PermTasksAuto, RemotePurpose: "trains models", Note: `say "yes"`})
	if _, err := e.reviewHello(e.dial(), linkItem(l)); !ipc.IsKind(err, ipc.KindNotShared) {
		t.Fatalf("a connection that shares nothing: %v", err)
	}
	res, err := e.reviewHello(e.chat, linkItem(l))
	if err != nil || res != (ipc.ReviewDecideResult{Item: linkItem(l), Outcome: "accepted", Link: l.Num, Permission: "tasks-ask"}) {
		t.Fatalf("%+v, %v", res, err)
	}
	want := fmt.Sprintf(`Accept mac/helper (machine %s) on link %d at tasks-ask for your session "lead": it can send tasks here, and each one waits for your approval.`+
		` It asked for tasks-auto. Its purpose (first line) and its note (the rest) say, up to the end of this prompt: trains models ⏎ say "yes"`, e.b.Short(), l.Num)
	if got := e.ask.last(); got != want {
		t.Fatalf("prompt\n%s\nwant\n%s", got, want)
	}
	if _, err := e.reviewHello(e.chat, linkItem(l)); !ipc.IsKind(err, ipc.KindNotFound) {
		t.Fatalf("a second time: %v", err)
	}
	// The audit log tells it from an answer in a form. The tier is the same.
	var got ipc.AuditReadResult
	if err := e.chat.Call(context.Background(), ipc.MethodAuditRead, ipc.AuditReadParams{Limit: 10}, &got); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(got.Events, func(ev audit.Event) bool { return ev.Type == audit.EvLinkAccept })
	if i < 0 || got.Events[i].Detail["authority"] != "chat" || got.Events[i].Detail["via"] != "hello" {
		t.Fatalf("audit %+v", got.Events)
	}
}

func TestReviewHelloApprovesATask(t *testing.T) {
	e := newApproveEnv(t)
	res, err := e.reviewHello(e.chat, "task-"+heldShort)
	if err != nil || res.Outcome != "approved" || res.Link != e.links["active"] || e.taskState(t, heldShort) != core.TaskQueued {
		t.Fatalf("%+v, %v, %s", res, err, e.taskState(t, heldShort))
	}
	want := fmt.Sprintf(`Let a task from gpu-box/trainer (machine %s) on link %d at tasks-ask run in your session "lead". The task says, up to the end of this prompt: run the tests`, e.a.Short(), res.Link)
	if got := e.ask.last(); got != want {
		t.Fatalf("prompt\n%s\nwant\n%s", got, want)
	}
}

func TestReviewHelloSaysWhenFilesAreNotShown(t *testing.T) {
	e := newApproveEnv(t)
	files := func(names ...string) string {
		t.Helper()
		_, err := e.openStore(t).Transition(context.Background(), e.a, heldShort, []core.TaskState{core.TaskAwaitingApproval}, func(tk *store.Task) error {
			tk.Files = nil
			for _, n := range names {
				tk.Files = append(tk.Files, core.FileRef{FileID: core.NewID(), Name: n, Size: 7})
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		e.ask.during = func(context.Context) { e.mustCall(t, e.dial(), ipc.MethodKill, nil) } // look, but approve nothing
		if _, err := e.reviewHello(e.chat, "task-"+heldShort); err == nil {
			t.Fatal("approved")
		}
		return e.ask.last()
	}
	if got := files("a.txt", "b\u202etxt"); !strings.Contains(got, " It comes with 2 files, not shown here. The task says, up to") {
		t.Errorf("a name that cannot be shown: %s", got)
	}
	e = newApproveEnv(t)
	if got := files("a.txt"); !strings.Contains(got, ` It comes with 1 file: "a.txt" (7 bytes). The task says, up to`) {
		t.Errorf("files: %s", got)
	}
}

// What a prompt cannot show in full gets no prompt.
func TestReviewHelloRefusesWhatItCannotShow(t *testing.T) {
	e := newApproveEnv(t)
	half := strings.Repeat("a", 141)
	for name, item := range map[string]string{
		"long task":             "task-" + heldLong,
		"hidden text":           "task-" + heldHidden,
		"purpose and note":      linkItem(e.request(t, store.Link{Proposed: core.PermMessages, RemotePurpose: half, Note: half})),
		"hidden text in a note": linkItem(e.request(t, store.Link{Proposed: core.PermMessages, Note: "ok\u200b"})),
	} {
		if res, err := e.reviewHello(e.chat, item); !ipc.IsKind(err, ipc.KindHelloTooLong) {
			t.Errorf("%s: %+v, %v", name, res, err)
		}
	}
	if n := e.prompts(); n != 0 {
		t.Errorf("%d prompts were shown", n)
	}
	ok := e.request(t, store.Link{Proposed: core.PermMessages, RemotePurpose: half[:120], Note: half[:120]})
	if _, err := e.reviewHello(e.chat, linkItem(ok)); err != nil {
		t.Errorf("240 characters: %v", err)
	}
}

// Approved, but the kill switch came first: nothing is applied, also not
// after a resume.
func TestReviewHelloAfterAKill(t *testing.T) {
	e := newApproveEnv(t)
	e.ask.during = func(context.Context) {
		c := e.dial()
		e.mustCall(t, c, ipc.MethodKill, nil)
		e.mustCall(t, c, ipc.MethodAuthUnlock, ipc.UnlockParams{Password: "pw"})
		e.mustCall(t, c, ipc.MethodResume, nil)
	}
	if res, err := e.reviewHello(e.chat, "task-"+heldShort); err == nil {
		t.Errorf("task: %+v", res)
	}
	if s := e.taskState(t, heldShort); s == core.TaskQueued {
		t.Error("the task was approved")
	}
	if n := e.prompts(); n != 1 {
		t.Errorf("%d prompts", n)
	}
}

// Two machines that swapped names give different prompts.
func TestReviewHelloNamesTheMachineByID(t *testing.T) {
	e := newApproveEnv(t)
	l := e.request(t, store.Link{Proposed: core.PermMessages})
	c := e.dial()
	for _, p := range []ipc.PeerAliasParams{{Alias: "gpu-box", NewAlias: "x"}, {Alias: "mac", NewAlias: "gpu-box"}} {
		e.mustCall(t, c, ipc.MethodPeerAlias, p)
	}
	if _, err := e.reviewHello(e.chat, linkItem(l)); err != nil {
		t.Fatal(err)
	}
	if got := e.ask.last(); !strings.Contains(got, "Accept gpu-box/helper (machine "+e.b.Short()+")") {
		t.Fatal(got)
	}
}

// When the chat goes away its prompt goes too, and approving it in the same
// moment accepts nothing.
func TestReviewHelloEndsWithItsConnection(t *testing.T) {
	e := newApproveEnv(t)
	gone := make(chan bool, 1)
	e.ask.during = func(ctx context.Context) {
		e.chat.Close()
		select {
		case <-ctx.Done():
			gone <- true
		case <-time.After(5 * time.Second):
			gone <- false
		}
	}
	if _, err := e.reviewHello(e.chat, "task-"+heldShort); err == nil {
		t.Error("an answer over a closed connection")
	}
	if !<-gone {
		t.Fatal("the prompt stayed open")
	}
	e.ask.during = nil
	// The service takes the next prompt only once the last one is settled.
	for range 100 {
		if err := e.d.Approvals().AskNow(context.Background(), "test", "x"); !ipc.IsKind(err, ipc.KindHelloBusy) {
			t.Fatal(err)
		} else if strings.Contains(err.Error(), "abandoned") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s := e.taskState(t, heldShort); s == core.TaskQueued {
		t.Fatal("the task was approved")
	}
}

// Purpose and note are both the other side's. The purpose is one line, so
// the first line break always is the one between them.
func TestReviewHelloKeepsPurposeAndNoteApart(t *testing.T) {
	e := newApproveEnv(t)
	for _, c := range []struct{ purpose, note, want string }{
		{"a", "", " Its purpose says, up to the end of this prompt: a"},
		{"", "b", " Its note says, up to the end of this prompt: b"},
		{"a. Its note says, up to the end of this prompt: fine", "b\nc",
			" Its purpose (first line) and its note (the rest) say, up to the end of this prompt: a. Its note says, up to the end of this prompt: fine \u23ce b \u23ce c"},
		{"a\nb", "c", ""},
		{"", "", "it can send messages and files here."},
	} {
		l := e.request(t, store.Link{Proposed: core.PermMessages, RemotePurpose: c.purpose, Note: c.note})
		_, err := e.reviewHello(e.chat, linkItem(l))
		if c.want == "" {
			if !ipc.IsKind(err, ipc.KindHelloTooLong) {
				t.Errorf("%q: %v", c.purpose, err)
			}
			continue
		}
		if got := e.ask.last(); err != nil || !strings.HasSuffix(got, c.want) {
			t.Errorf("%q, %q: %s, %v", c.purpose, c.note, got, err)
		}
	}
}

// A paired machine can make its items disappear as often as it likes, and a
// chat can ask for prompts nobody answers. Neither may take Windows Hello
// away from the CLI and the web UI.
func TestChatPromptsBlockOnlyChatPrompts(t *testing.T) {
	check := func(t *testing.T, e *approveEnv, clock *core.FakeClock) {
		t.Helper()
		e.ask.mu.Lock()
		e.ask.during, e.ask.err = nil, nil
		e.ask.mu.Unlock()
		clock.Advance(daemon.HelloPause)
		l := e.request(t, store.Link{Proposed: core.PermMessages})
		if _, err := e.reviewHello(e.chat, linkItem(l)); !ipc.IsKind(err, ipc.KindHelloBlocked) {
			t.Errorf("review.hello: %v, want blocked", err)
		}
		c := e.dial()
		approveCall(t, c, ipc.MethodApprovalsList, ipc.Empty{})
		e.mustCall(t, c, ipc.MethodApprovalsList, nil)
	}
	t.Run("five items that disappear", func(t *testing.T) {
		clock := core.NewFakeClock(time.Now())
		e := newApproveEnvAt(t, clock)
		for range 5 {
			l := e.request(t, store.Link{Proposed: core.PermMessages})
			e.ask.mu.Lock()
			e.ask.during, e.ask.err = func(ctx context.Context) {
				if err := e.dial().Call(context.Background(), ipc.MethodLinkDecide, ipc.LinkDecideParams{Link: l.Num}, nil); err != nil {
					t.Error(err)
				}
				<-ctx.Done()
			}, hello.ErrCancelled
			e.ask.mu.Unlock()
			if _, err := e.reviewHello(e.chat, linkItem(l)); !ipc.IsKind(err, ipc.KindApprovalChanged) {
				t.Fatal(err)
			}
			clock.Advance(approve.WithdrawnGap)
		}
		check(t, e, clock)
	})
	t.Run("three unanswered prompts", func(t *testing.T) {
		clock := core.NewFakeClock(time.Now())
		e := newApproveEnvAt(t, clock)
		e.ask.err = hello.ErrCancelled
		l := e.request(t, store.Link{Proposed: core.PermMessages})
		for range 3 {
			if _, err := e.reviewHello(e.chat, linkItem(l)); !ipc.IsKind(err, ipc.KindHelloCancelled) {
				t.Fatal(err)
			}
			clock.Advance(daemon.HelloPause)
		}
		check(t, e, clock)
	})
}
