package daemon

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

// localEnv builds a chat the way the outbox stores one for a local peer.
func localEnv(t *testing.T, clock core.Clock, from core.MachineID, to core.MachineID) core.Envelope {
	t.Helper()
	env, err := core.NewEnvelope(clock, from, to, core.KindChat, core.ChatBody{Text: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	env.LinkID = core.NewID()
	return env
}

// Deliver is Inbound's handling after decryption: the receiving end of a
// same-machine link gets the envelope from the mirror peer (alias local),
// deduplicated and confirmed like any other.
func TestInboundDeliverLocal(t *testing.T) {
	f := newInboundFixture(t)
	f.in = NewInbound(f.me, LocalPeers{PeerStore: f.peers}, f.dedup, f.prekeys, f.registry, f.sender, f.clock, f.killed.Load, nil)
	var seen store.Peer
	f.registry.Register(core.KindChat, HandlerFunc(func(_ context.Context, p store.Peer, env core.Envelope) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		if err, ok := f.failing[env.ID]; ok {
			delete(f.failing, env.ID)
			return err
		}
		seen = p
		f.handled = append(f.handled, env.ID)
		return nil
	}))
	ctx := context.Background()
	env := localEnv(t, f.clock, f.me.MachineID(), core.LocalB)

	f.failing[env.ID] = Retryable(errors.New("busy"))
	if err := f.in.Deliver(ctx, core.LocalA, env); err == nil {
		t.Fatal("a retryable handler failure was swallowed")
	}
	if seen, _ := f.dedup.Seen(ctx, env.ID); seen {
		t.Fatal("marked seen after a retryable failure")
	}
	if err := f.in.Deliver(ctx, core.LocalA, env); err != nil {
		t.Fatal(err)
	}
	if err := f.in.Deliver(ctx, core.LocalA, env); err != nil { // a duplicate
		t.Fatal(err)
	}
	if got := f.handledIDs(); !slices.Equal(got, []string{env.ID}) {
		t.Fatalf("handled %v", got)
	}
	if seen.MachineID != core.LocalA || seen.Alias != core.LocalAlias {
		t.Fatalf("handler saw peer %+v", seen)
	}
	// Receipts go back to the sender through the outbox at once (no relay
	// connection flushes them).
	var to []core.MachineID
	for _, e := range f.sender.ofKind(core.KindControlDelivered) {
		to = append(to, e.To)
	}
	if ids := deliveredIDs(t, f.sender); len(ids) < 1 || ids[0] != env.ID || !slices.Contains(to, core.LocalA) {
		t.Fatalf("receipts %v to %v", ids, to)
	}
}

// The kill switch stops loopback delivery on the receiving end too: the
// envelope is not handled and the outbox keeps it for after resume.
func TestInboundDeliverLocalWhileKilled(t *testing.T) {
	f := newInboundFixture(t)
	f.in = NewInbound(f.me, LocalPeers{PeerStore: f.peers}, f.dedup, f.prekeys, f.registry, f.sender, f.clock, f.killed.Load, nil)
	f.killed.Store(true)
	env := localEnv(t, f.clock, f.me.MachineID(), core.LocalB)
	if err := f.in.Deliver(context.Background(), core.LocalA, env); !errors.Is(err, core.ErrKilled) {
		t.Fatalf("Deliver while killed: %v", err)
	}
	if len(f.handledIDs()) != 0 {
		t.Fatal("handled while killed")
	}
}

// Deliver takes envelopes from the local peers only (a real peer's come
// sealed through the relay). The usual ID and timestamp checks apply: a
// bad envelope is dropped without an error, so the outbox does not retry it.
func TestInboundDeliverLocalChecks(t *testing.T) {
	f := newInboundFixture(t)
	f.in = NewInbound(f.me, LocalPeers{PeerStore: f.peers}, f.dedup, f.prekeys, f.registry, f.sender, f.clock, f.killed.Load, nil)
	ctx := context.Background()
	if err := f.in.Deliver(ctx, f.gpu.rec.MachineID, localEnv(t, f.clock, f.me.MachineID(), core.LocalB)); err == nil {
		t.Fatal("delivered from a real peer without a frame")
	}
	bad := localEnv(t, f.clock, f.me.MachineID(), core.LocalB)
	bad.ID = "not-an-id"
	if err := f.in.Deliver(ctx, core.LocalA, bad); err != nil {
		t.Fatal(err)
	}
	old := localEnv(t, core.NewFakeClock(testEpoch.Add(-core.MaxMessageAge-time.Hour)), f.me.MachineID(), core.LocalB)
	if err := f.in.Deliver(ctx, core.LocalA, old); err != nil {
		t.Fatal(err)
	}
	if len(f.handledIDs()) != 0 {
		t.Fatalf("handled %v", f.handledIDs())
	}
}
