package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

// fakeLocal records what the outbox hands to the receiving end of a
// same-machine link, and fails the envelopes in fail once.
type fakeLocal struct {
	mu   sync.Mutex
	got  []localDelivery
	fail map[string]error
	done chan struct{} // receives one value per delivery (nil: none)
}

type localDelivery struct {
	from core.MachineID
	env  core.Envelope
}

func (l *fakeLocal) Deliver(_ context.Context, from core.MachineID, env core.Envelope) error {
	l.mu.Lock()
	if err, ok := l.fail[env.ID]; ok {
		delete(l.fail, env.ID)
		l.mu.Unlock()
		return err
	}
	l.got = append(l.got, localDelivery{from, env})
	done := l.done
	l.mu.Unlock()
	if done != nil {
		done <- struct{}{}
	}
	return nil
}

func (l *fakeLocal) deliveries() []localDelivery {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]localDelivery(nil), l.got...)
}

func newLocalOutboundFixture(t *testing.T) (*outboundFixture, *fakeLocal) {
	t.Helper()
	f := newOutboundFixture(t)
	f.o = NewOutbound(f.me, LocalPeers{PeerStore: f.peers}, f.outbox, f.slot, f.clock, func() bool { return f.killed }, nil)
	l := &fakeLocal{fail: map[string]error{}}
	f.o.SetLocal(l)
	return f, l
}

func (f *outboundFixture) sendLocal(t *testing.T, to core.MachineID, text string) string {
	t.Helper()
	id, err := f.o.SendEnvelope(context.Background(), to, core.KindChat, "01JLINK", core.ChatBody{Text: text})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// An envelope to a local peer goes through the outbox like any other, but
// the send loop hands it to the receiving end as coming from the mirror
// peer, never to the relay, and deletes it once handled. It works with no
// relay connection at all.
func TestOutboundDeliversLocalItemsWithoutTheRelay(t *testing.T) {
	f, l := newLocalOutboundFixture(t)
	f.slot.set(nil) // offline
	a := f.sendLocal(t, core.LocalB, "one")
	f.clock.Advance(time.Millisecond) // the fake outbox orders by CreatedAt
	b := f.sendLocal(t, core.LocalA, "two")
	f.clock.Advance(time.Millisecond)
	c := f.sendLocal(t, core.LocalB, "three")
	if _, ok := f.outbox.item(a); !ok {
		t.Fatal("not queued in the outbox")
	}
	f.pass(t)
	got := l.deliveries()
	if len(got) != 3 {
		t.Fatalf("deliveries %+v", got)
	}
	want := []struct {
		id   string
		from core.MachineID
		text string
	}{{a, core.LocalA, "one"}, {b, core.LocalB, "two"}, {c, core.LocalA, "three"}}
	for i, w := range want {
		var body core.ChatBody
		_ = json.Unmarshal(got[i].env.Body, &body)
		if got[i].env.ID != w.id || got[i].from != w.from || body.Text != w.text || got[i].env.LinkID != "01JLINK" ||
			got[i].env.Kind != core.KindChat {
			t.Fatalf("delivery %d = %+v (%s), want %+v", i, got[i], body.Text, w)
		}
	}
	for _, id := range []string{a, b, c} {
		if _, ok := f.outbox.item(id); ok {
			t.Fatalf("delivered item %s still in the outbox", id)
		}
	}
	if len(f.mb.sentFrames()) != 0 {
		t.Fatal("a local item went to the relay")
	}
}

// While offline only local items are attempted, however many items wait
// for the relay ahead of them; the relay's items stay pending.
func TestOutboundLocalItemsDoNotWaitBehindTheRelay(t *testing.T) {
	f, l := newLocalOutboundFixture(t)
	f.slot.set(nil)
	var remote []string
	for range outboundBatch + 5 {
		remote = append(remote, f.send(t, "for the relay"))
	}
	local := f.sendLocal(t, core.LocalB, "local")
	f.pass(t)
	if got := l.deliveries(); len(got) != 1 || got[0].env.ID != local {
		t.Fatalf("local deliveries %+v", got)
	}
	for _, id := range remote {
		if it := f.status(t, id); it.Status != store.OutboxPending || it.Attempts != 0 {
			t.Fatalf("remote item %s touched while offline: %+v", id, it)
		}
	}
	// Online again: the relay's items go to the relay, nothing more locally.
	f.slot.set(f.mb)
	f.pass(t)
	if len(f.mb.sentFrames()) != outboundBatch {
		t.Fatalf("relay sends %d", len(f.mb.sentFrames()))
	}
	if len(l.deliveries()) != 1 {
		t.Fatal("redelivered a local item")
	}
}

// A retryable failure on the receiving end backs the item off like a relay
// failure; it is delivered on a later pass, in order with later items.
func TestOutboundRetriesLocalItems(t *testing.T) {
	f, l := newLocalOutboundFixture(t)
	a := f.sendLocal(t, core.LocalB, "first")
	l.mu.Lock()
	l.fail[a] = Retryable(errors.New("store busy"))
	l.mu.Unlock()
	f.pass(t)
	it := f.status(t, a)
	if it.Status != store.OutboxPending || it.Attempts != 1 || !it.NextAttempt.After(f.clock.Now()) {
		t.Fatalf("after a failed delivery: %+v", it)
	}
	if len(l.deliveries()) != 0 {
		t.Fatal("delivered")
	}
	f.pass(t) // not due yet
	if len(l.deliveries()) != 0 {
		t.Fatal("retried before the backoff")
	}
	f.clock.Advance(backoffDelay(1))
	f.pass(t)
	if got := l.deliveries(); len(got) != 1 || got[0].env.ID != a {
		t.Fatalf("after the backoff: %+v", got)
	}
}

// The kill switch stops loopback delivery like relay sends: nothing is
// handed over while it is on, and direct sends are refused.
func TestOutboundKillSwitchStopsLocalDelivery(t *testing.T) {
	f, l := newLocalOutboundFixture(t)
	id := f.sendLocal(t, core.LocalB, "while killed")
	f.killed = true
	f.pass(t)
	if len(l.deliveries()) != 0 {
		t.Fatal("delivered while killed")
	}
	if err := f.o.SendDirect(context.Background(), LocalPeer(core.LocalB), core.KindLinkClosed,
		core.LinkClosedBody{LinkID: core.NewID(), Reason: core.CloseUnknownLink}); !errors.Is(err, core.ErrKilled) {
		t.Fatalf("SendDirect while killed: %v", err)
	}
	f.killed = false
	f.pass(t)
	if got := l.deliveries(); len(got) != 1 || got[0].env.ID != id {
		t.Fatalf("after resume: %+v", got)
	}
}

// SendDirect to a local peer hands the envelope over at once, on its own
// goroutine, even with no relay connection.
func TestOutboundSendDirectLocal(t *testing.T) {
	f, l := newLocalOutboundFixture(t)
	l.done = make(chan struct{}, 1)
	f.slot.set(nil)
	linkID := core.NewID()
	if err := f.o.SendDirect(context.Background(), LocalPeer(core.LocalA), core.KindLinkClosed,
		core.LinkClosedBody{LinkID: linkID, Reason: core.CloseUnknownLink}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-l.done:
	case <-time.After(5 * time.Second):
		t.Fatal("not delivered")
	}
	f.o.Wait()
	got := l.deliveries()
	if len(got) != 1 || got[0].from != core.LocalB || got[0].env.Kind != core.KindLinkClosed {
		t.Fatalf("direct delivery %+v", got)
	}
	if n := f.outbox.len(); n != 0 {
		t.Fatalf("SendDirect used the outbox: %d items", n)
	}
	if !slices.Contains([]core.MachineID{core.LocalA}, got[0].env.ToMachine) {
		t.Fatalf("addressed to %s", got[0].env.ToMachine)
	}
}
