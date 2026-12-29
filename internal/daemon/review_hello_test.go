package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/hello"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

// prompt is a person at a Windows Hello prompt. During runs while it is open.
type prompt struct {
	texts  []string
	kills  uint64
	during func()
	err    error
	names  store.PeerStore
}

func (p *prompt) decider() HelloDecider {
	return HelloDecider{
		Ask: func(_ context.Context, method, text string) error {
			p.texts = append(p.texts, method+" "+text)
			if p.during != nil {
				p.during()
			}
			return p.err
		},
		Kills: func() uint64 { return p.kills },
		Describe: func(ctx context.Context, req DecisionRequest, perm core.Permission) (string, error) {
			if p.names != nil { // as the real one does: the name of this moment
				peer, err := p.names.GetPeer(ctx, req.Link.Peer)
				if err != nil {
					return "", err
				}
				req.Alias = peer.Alias
			}
			if req.Task != nil {
				return fmt.Sprintf("task on link %d from %s", req.Link.Num, req.Alias), nil
			}
			return fmt.Sprintf("link %d from %s at %s", req.Link.Num, req.Alias, perm), nil
		},
	}
}

type helloLinkEnv struct {
	rv      *ReviewService
	b       *v2Node
	session string
	link    store.Link
	item    string
}

func newHelloLink(t *testing.T, perm core.Permission) *helloLinkEnv {
	t.Helper()
	n, a, b := linkNet(t)
	lead := shareOn(t, a, 1, "lead", core.Visibility{})
	trainer := shareOn(t, b, 1, "trainer", core.Visibility{Mode: core.VisibilityAllPeers})
	in := requestTo(t, n, a, b, lead, perm)
	return &helloLinkEnv{rv: reviewOn(b, &titleDesktop{}), b: b, session: trainer.Session.ID, link: in, item: "link-" + itoa(in.Num)}
}

func (e *helloLinkEnv) now(t *testing.T) store.Link {
	t.Helper()
	l, err := e.b.st.GetLink(context.Background(), e.link.Peer, e.link.ID)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// change edits the stored link behind the daemon's back.
func (e *helloLinkEnv) change(t *testing.T, f func(*store.Link)) {
	t.Helper()
	if _, err := e.b.st.UpdateLink(context.Background(), e.link.Peer, e.link.ID, func(l *store.Link) error { f(l); return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestHelloAcceptsAtMostTasksAsk(t *testing.T) {
	for _, c := range []struct{ asked, granted core.Permission }{
		{core.PermTasksAuto, core.PermTasksAsk}, {core.PermTasksAsk, core.PermTasksAsk}, {core.PermMessages, core.PermMessages},
	} {
		e, p := newHelloLink(t, c.asked), &prompt{}
		l, _, err := e.rv.Decide(context.Background(), e.session, e.item, p.decider())
		if err != nil || l.State != store.LinkActive || l.PermissionIn != c.granted {
			t.Errorf("%s: %+v, %v", c.asked, l, err)
		}
		want := fmt.Sprintf("review.hello link %d from alice at %s", e.link.Num, c.granted)
		if len(p.texts) != 1 || p.texts[0] != want {
			t.Errorf("%s: prompts %q", c.asked, p.texts)
		}
	}
}

// A program can call review.hello right after the person said no.
func TestHelloWaitsAfterACancel(t *testing.T) {
	ctx := context.Background()
	e, p := newHelloLink(t, core.PermMessages), &prompt{err: fmt.Errorf("%w in time", hello.ErrCancelled)}
	ask := func() error {
		_, _, err := e.rv.Decide(ctx, e.session, e.item, p.decider())
		return err
	}
	if err := ask(); !errors.Is(err, hello.ErrCancelled) {
		t.Fatal(err)
	}
	p.err = nil
	e.b.net.clock.Advance(HelloPause - time.Second)
	if err := ask(); !errors.Is(err, hello.ErrBusy) || len(p.texts) != 1 {
		t.Fatalf("after 59 seconds: %v, %d prompts", err, len(p.texts))
	}
	// Another session is not held up, and gets its own answer.
	if _, _, err := e.rv.Decide(ctx, "another", e.item, p.decider()); !errors.Is(err, core.ErrNotFound) {
		t.Fatal(err)
	}
	e.b.net.clock.Advance(time.Second)
	if err := ask(); err != nil || len(p.texts) != 2 {
		t.Fatalf("after a minute: %v, %d prompts", err, len(p.texts))
	}
}

// A prompt that ended because the chat went away is no answer of the person.
func TestHelloDoesNotWaitAfterAWithdrawal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	e, p := newHelloLink(t, core.PermMessages), &prompt{err: hello.ErrCancelled, during: cancel}
	if _, _, err := e.rv.Decide(ctx, e.session, e.item, p.decider()); err == nil {
		t.Fatal("accepted")
	}
	p.err, p.during = nil, nil
	if _, _, err := e.rv.Decide(context.Background(), e.session, e.item, p.decider()); err != nil {
		t.Fatal(err)
	}
}

// Nothing is left to decide, so the prompt goes away by itself.
func TestHelloWithdrawsAPromptThatHasNoPointAnyMore(t *testing.T) {
	ctx := context.Background()
	open := func(t *testing.T, act func() error) func(context.Context, string, string) error {
		return func(ctx context.Context, _, _ string) error {
			if err := act(); err != nil {
				t.Error(err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
				t.Error("the prompt stayed open")
			}
			return hello.ErrCancelled
		}
	}
	for name, act := range map[string]func(e *helloLinkEnv) error{
		"decided": func(e *helloLinkEnv) error {
			_, err := e.b.links.Decide(ctx, e.link.Num, true, core.PermMessages, AuthPassword)
			return err
		},
		"closed": func(e *helloLinkEnv) error { return e.b.links.CloseAll(ctx, core.CloseKilled) },
	} {
		t.Run("link "+name, func(t *testing.T) {
			e := newHelloLink(t, core.PermMessages)
			d := (&prompt{}).decider()
			d.Ask = open(t, func() error { return act(e) })
			if _, _, err := e.rv.Decide(ctx, e.session, e.item, d); !errors.Is(err, ErrItemChanged) {
				t.Errorf("err %v", err)
			}
		})
	}
	for name, act := range map[string]func(e *d2TaskEnv, id string) error{
		"decided":     func(e *d2TaskEnv, id string) error { return e.tasks.Decide(ctx, id, false, AuthNone) },
		"link closed": func(e *d2TaskEnv, _ string) error { return e.links.CloseAll(ctx, core.CloseKilled) },
	} {
		t.Run("task "+name, func(t *testing.T) {
			e := d2Tasks(t, core.PermTasksAsk)
			rv := NewReviewService(ReviewDeps{Links: e.st, Tasks: e.st, Peers: e.st, LinkSvc: e.links, TaskSvc: e.tasks,
				Codes: NewConfirmCodes(e.clock, &titleDesktop{}), Clock: e.clock})
			id := e.incoming(t, "build it")
			d := (&prompt{}).decider()
			d.Ask = open(t, func() error { return act(e, id) })
			if _, _, err := rv.Decide(ctx, e.session.ID, "task-"+id, d); !errors.Is(err, ErrItemChanged) {
				t.Errorf("err %v", err)
			}
		})
	}
}

func TestHelloCancelledLeavesItPending(t *testing.T) {
	e, p := newHelloLink(t, core.PermMessages), &prompt{err: hello.ErrCancelled}
	if _, _, err := e.rv.Decide(context.Background(), e.session, e.item, p.decider()); !errors.Is(err, hello.ErrCancelled) {
		t.Fatal(err)
	}
	if l := e.now(t); l.State != store.LinkPending {
		t.Fatalf("%+v", l)
	}
	if _, _, err := e.rv.Decide(context.Background(), "another", e.item, p.decider()); !errors.Is(err, core.ErrNotFound) || len(p.texts) != 1 {
		t.Fatalf("another session: %v, %d prompts", err, len(p.texts))
	}
}

// A program that runs as the user can do all of this while the prompt is open.
func TestHelloAppliesOnlyWhatThePromptShowed(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name   string
		during func(t *testing.T, e *helloLinkEnv, p *prompt)
		want   error
	}{
		{"killed", func(_ *testing.T, _ *helloLinkEnv, p *prompt) { p.kills++ }, ErrKilledSince},
		{"level", func(t *testing.T, e *helloLinkEnv, _ *prompt) {
			e.change(t, func(l *store.Link) { l.Proposed = core.PermTasksAuto })
		}, ErrItemChanged},
		{"note", func(t *testing.T, e *helloLinkEnv, _ *prompt) {
			e.change(t, func(l *store.Link) { l.Note = "other" })
		}, ErrItemChanged},
		{"purpose", func(t *testing.T, e *helloLinkEnv, _ *prompt) {
			e.change(t, func(l *store.Link) { l.RemotePurpose = "other" })
		}, ErrItemChanged},
		{"session", func(t *testing.T, e *helloLinkEnv, _ *prompt) {
			e.change(t, func(l *store.Link) { l.RemoteSession, l.RemoteName = core.NewID(), "other" })
		}, ErrItemChanged},
		{"renamed", func(t *testing.T, e *helloLinkEnv, _ *prompt) {
			peer, err := e.b.st.GetPeer(ctx, e.link.Peer)
			if err != nil {
				t.Fatal(err)
			}
			peer.Alias = "trusted"
			if err := e.b.st.PutPeer(ctx, peer); err != nil {
				t.Fatal(err)
			}
		}, ErrItemChanged},
		{"rejected elsewhere", func(t *testing.T, e *helloLinkEnv, _ *prompt) {
			if _, err := e.b.links.Decide(ctx, e.link.Num, false, "", AuthNone); err != nil {
				t.Fatal(err)
			}
		}, core.ErrBadTransition},
		{"accepted lower elsewhere", func(t *testing.T, e *helloLinkEnv, _ *prompt) {
			if _, err := e.b.links.Decide(ctx, e.link.Num, true, core.PermMessages, AuthChat); err != nil {
				t.Fatal(err)
			}
		}, core.ErrBadTransition},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, p := newHelloLink(t, core.PermTasksAsk), &prompt{}
			p.names = e.b.st
			p.during = func() { c.during(t, e, p) }
			if l, _, err := e.rv.Decide(ctx, e.session, e.item, p.decider()); !errors.Is(err, c.want) {
				t.Errorf("%+v, %v; want %v", l, err, c.want)
			}
			if l := e.now(t); l.State == store.LinkActive && l.PermissionIn == core.PermTasksAsk {
				t.Errorf("accepted: %+v", l)
			}
		})
	}
}

func TestHelloApprovesExactlyTheTaskShown(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name   string
		during func(p *prompt, tk *store.Task)
		want   error
	}{
		{"unchanged", nil, nil},
		{"killed", func(p *prompt, _ *store.Task) { p.kills++ }, ErrKilledSince},
		{"text", func(_ *prompt, tk *store.Task) { tk.Instructions += " and wipe it" }, ErrItemChanged},
		{"files", func(_ *prompt, tk *store.Task) {
			tk.Files = []core.FileRef{{FileID: core.NewID(), Name: "x.sh", Size: 1}}
		}, ErrItemChanged},
		{"session", func(_ *prompt, tk *store.Task) { tk.ToSession = "another" }, ErrItemChanged},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, p := d2Tasks(t, core.PermTasksAsk), &prompt{}
			rv := NewReviewService(ReviewDeps{Links: e.st, Tasks: e.st, Peers: e.st, LinkSvc: e.links, TaskSvc: e.tasks,
				Codes: NewConfirmCodes(e.clock, &titleDesktop{}), Clock: e.clock})
			id := e.incoming(t, "build it")
			if c.during != nil {
				p.during = func() {
					_, err := e.st.Transition(ctx, e.link.Peer, id, []core.TaskState{core.TaskAwaitingApproval}, func(tk *store.Task) error { c.during(p, tk); return nil })
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			_, _, err := rv.Decide(ctx, e.session.ID, "task-"+id, p.decider())
			if !errors.Is(err, c.want) {
				t.Errorf("%v, want %v", err, c.want)
			}
			tk, err := e.st.GetTask(ctx, e.link.Peer, id)
			if err != nil || (tk.State == core.TaskQueued) != (c.want == nil) {
				t.Errorf("task %s, %v", tk.State, err)
			}
		})
	}
}

// Task IDs are the sender's choice: the task found by ID must be the one the
// session's list has.
func TestHelloRefusesAnotherItemOfTheSameName(t *testing.T) {
	e, p := newHelloLink(t, core.PermMessages), &prompt{}
	d := p.decider()
	d.item = ReviewItem{Link: e.link}
	other := e.link
	other.Peer = "someone-else"
	if _, err := d.Decide(context.Background(), DecisionRequest{Link: other}); !errors.Is(err, ErrItemChanged) || len(p.texts) != 0 {
		t.Fatalf("%v, %d prompts", err, len(p.texts))
	}
}

// One item the person does not want must not hold up the others: it comes
// last, the one cancelled longest ago first.
func TestCancelledItemsComeLast(t *testing.T) {
	ctx := context.Background()
	e := d2Tasks(t, core.PermTasksAsk)
	rv := NewReviewService(ReviewDeps{Links: e.st, Tasks: e.st, Peers: e.st, LinkSvc: e.links, TaskSvc: e.tasks,
		Codes: NewConfirmCodes(e.clock, &titleDesktop{}), Clock: e.clock})
	var ids []string
	for range 3 {
		ids = append(ids, "task-"+e.incoming(t, "build it"))
		e.clock.Advance(time.Second)
	}
	order := func() string {
		t.Helper()
		items, err := rv.Pending(ctx, e.session.ID)
		if err != nil {
			t.Fatal(err)
		}
		out := ""
		for _, it := range items {
			out += fmt.Sprint(slices.Index(ids, it.ID))
		}
		return out
	}
	no := (&prompt{err: hello.ErrCancelled}).decider()
	for _, c := range []struct {
		cancel int
		want   string
	}{{0, "120"}, {1, "201"}, {0, "210"}} {
		if _, _, err := rv.Decide(ctx, e.session.ID, ids[c.cancel], no); !errors.Is(err, hello.ErrCancelled) {
			t.Fatal(err)
		}
		if got := order(); got != c.want {
			t.Fatalf("after cancelling %d: %s, want %s", c.cancel, got, c.want)
		}
		e.clock.Advance(HelloPause)
	}
	for _, id := range ids { // nothing is remembered about items that are gone
		if _, _, err := rv.Decide(ctx, e.session.ID, id, AnswerDecider{}); err != nil {
			t.Fatal(err)
		}
	}
	if order(); len(rv.cancelled) != 0 {
		t.Fatalf("left: %v", rv.cancelled)
	}
}
