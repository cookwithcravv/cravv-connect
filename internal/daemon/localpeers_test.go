package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

// The two local peers are synthetic: every lookup finds them (alias local,
// never paused, no key), but they are never stored, listed as devices,
// renamed or deleted, and no paired machine may take the alias local.
func TestLocalPeersDecorator(t *testing.T) {
	ctx := context.Background()
	mem := newMemPeers()
	gpu := newTestPeer(t, "gpu-box")
	mustPut(t, mem, gpu.rec)
	ps := LocalPeers{PeerStore: mem}

	for _, id := range []core.MachineID{core.LocalA, core.LocalB} {
		p, err := ps.GetPeer(ctx, id)
		if err != nil || p.MachineID != id || p.Alias != core.LocalAlias || p.Paused || p.PausedByPeer || p.IK != nil {
			t.Fatalf("GetPeer(%s) = %+v, %v", id, p, err)
		}
	}
	if p, err := ps.GetPeer(ctx, gpu.rec.MachineID); err != nil || p.Alias != "gpu-box" {
		t.Fatalf("a paired machine: %+v, %v", p, err)
	}
	list, err := ps.ListPeers(ctx)
	if err != nil || len(list) != 1 || list[0].Alias != "gpu-box" {
		t.Fatalf("ListPeers = %+v, %v", list, err)
	}
	if _, err := ps.GetPeerByAlias(ctx, core.LocalAlias); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("GetPeerByAlias(local): %v", err)
	}
	if err := ps.PutPeer(ctx, store.Peer{MachineID: core.LocalA, Alias: "x", Paused: true}); !errors.Is(err, ErrLocalMachine) {
		t.Fatalf("PutPeer(local.a): %v", err)
	}
	if err := ps.DeletePeer(ctx, core.LocalB); !errors.Is(err, ErrLocalMachine) {
		t.Fatalf("DeletePeer(local.b): %v", err)
	}
	renamed := gpu.rec
	renamed.Alias = core.LocalAlias
	if err := ps.PutPeer(ctx, renamed); !errors.Is(err, ErrReservedAlias) {
		t.Fatalf("PutPeer with alias local: %v", err)
	}
	if p, _ := mem.GetPeer(ctx, gpu.rec.MachineID); p.Alias != "gpu-box" {
		t.Fatalf("refused rename stored: %+v", p)
	}
}

// The human cannot pause, resume, unpair or rename "local": the kill
// switch and disconnect cover it, and no paired machine may be renamed to it.
func TestPeerServiceRefusesTheLocalMachine(t *testing.T) {
	ctx := context.Background()
	f := newPeerFixture(t)
	f.svc = NewPeerService(LocalPeers{PeerStore: f.peers}, f.slot, f.out, f.audit, core.NewFakeClock(testEpoch))
	for _, name := range []string{"local", "LOCAL", string(core.LocalA), string(core.LocalB)} {
		if err := f.svc.Pause(ctx, name); !errors.Is(err, ErrLocalMachine) {
			t.Errorf("Pause(%s): %v", name, err)
		}
		if err := f.svc.Resume(ctx, name); !errors.Is(err, ErrLocalMachine) {
			t.Errorf("Resume(%s): %v", name, err)
		}
		if err := f.svc.Unpair(ctx, name); !errors.Is(err, ErrLocalMachine) {
			t.Errorf("Unpair(%s): %v", name, err)
		}
		if err := f.svc.SetAlias(ctx, name, "other"); !errors.Is(err, ErrLocalMachine) {
			t.Errorf("SetAlias(%s): %v", name, err)
		}
	}
	if err := f.svc.SetAlias(ctx, "gpu-box", "Local"); !errors.Is(err, ErrReservedAlias) {
		t.Fatalf("rename to local: %v", err)
	}
	if len(f.out.direct) != 0 || len(f.out.envs) != 0 {
		t.Fatalf("sent something: %+v %+v", f.out.direct, f.out.envs)
	}
	if p, _, err := f.svc.Resolve(ctx, string(core.LocalA)); err != nil || p.Alias != core.LocalAlias {
		t.Fatalf("Resolve(local.a) = %+v, %v", p, err)
	}
}

// A machine that calls itself "local" is not suggested under that name,
// and the human cannot pair it as "local": the name is this machine's.
func TestPairingReservesTheLocalAlias(t *testing.T) {
	ctx := context.Background()
	rooms := newMemRooms()
	a := newPairSide(t, rooms, "a", true)
	b := newPairSide(t, rooms, "Local", false)
	pendingA, code, err := a.svc.Start(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	prop, err := b.svc.Join(ctx, code, true)
	if err != nil {
		t.Fatal(err)
	}
	propA, err := a.svc.Await(ctx, pendingA)
	if err != nil {
		t.Fatal(err)
	}
	if propA.SuggestedName == core.LocalAlias || propA.SuggestedName == "" {
		t.Fatalf("suggested %q", propA.SuggestedName)
	}
	if _, err := a.svc.Finalize(ctx, pendingA, "LOCAL", true); !errors.Is(err, ErrReservedAlias) {
		t.Fatalf("finalize as local: %v", err)
	}
	alias, err := a.svc.Finalize(ctx, pendingA, "", true)
	if err != nil || alias != propA.SuggestedName {
		t.Fatalf("finalize with the suggestion: %q, %v", alias, err)
	}
	if _, err := b.svc.Finalize(ctx, prop.PendingID, "a", true); err != nil {
		t.Fatal(err)
	}
}

// Presence never pings or times out a same-machine link: both ends are this
// daemon, and a session that goes away or closes tells the other end itself.
func TestPresenceSkipsLocalLinks(t *testing.T) {
	ctx := context.Background()
	st := d2Store(t)
	clock := core.NewFakeClock(testEpoch)
	sender := &recordingSender{}
	closer := &recordingCloser{}
	p := NewPresenceService(st, LocalPeers{PeerStore: st}, closer, sender, clock, nil)
	p.SetOnline(func() bool { return true })
	for _, peer := range []core.MachineID{core.LocalA, core.LocalB} {
		if _, err := st.InsertLink(ctx, store.Link{Peer: peer, ID: "L1", Direction: store.LinkInbound, Session: string(peer),
			PermissionIn: core.PermMessages, State: store.LinkActive, CreatedAt: testEpoch, UpdatedAt: testEpoch}); err != nil {
			t.Fatal(err)
		}
	}
	for elapsed := time.Duration(0); elapsed < core.PresenceTimeout+core.AwayGrace+time.Hour; elapsed += core.PresenceInterval {
		if err := p.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		clock.Advance(core.PresenceInterval)
	}
	if len(sender.direct) != 0 || len(closer.closed) != 0 {
		t.Fatalf("pinged %d, closed %d", len(sender.direct), len(closer.closed))
	}
	ls, _ := st.ListLinks(ctx, store.LinkFilter{})
	for _, l := range ls {
		if l.State != store.LinkActive || !l.PresenceAway.IsZero() {
			t.Fatalf("local link changed: %+v", l)
		}
	}
}

type recordingCloser struct{ closed []store.Link }

func (c *recordingCloser) ClosePresence(_ context.Context, l store.Link) error {
	c.closed = append(c.closed, l)
	return nil
}

// Offers are for paired machines: "local" and the local peer IDs look
// like an unknown machine, whatever the case.
func TestOffersRefuseTheLocalMachine(t *testing.T) {
	ctx := context.Background()
	st := d2Store(t)
	d2Peer(t, st, "mac")
	rules, proj := offerTree(t)
	svc := NewOfferService(st, offerPeers{LocalPeers{PeerStore: st}}, rules, core.NewFakeClock(d2Epoch), nil)
	svc.goos = "linux" // on Windows Set and Remove refuse every machine
	for _, name := range []string{"local", "LOCAL", string(core.LocalA), "Local.B"} {
		if _, err := svc.Set(ctx, OfferInput{Peer: name, Label: "x", Folder: proj, Permission: core.PermMessages, Force: true}, AuthPassword); !errors.Is(err, core.ErrNotFound) {
			t.Errorf("Set(%s): %v", name, err)
		}
		if _, err := svc.Remove(ctx, name, "x", AuthPassword); !errors.Is(err, core.ErrNotFound) {
			t.Errorf("Remove(%s): %v", name, err)
		}
		if _, err := svc.List(ctx, name); !errors.Is(err, core.ErrNotFound) {
			t.Errorf("List(%s): %v", name, err)
		}
	}
	if all, _ := st.ListOffers(ctx, ""); len(all) != 0 {
		t.Fatalf("offers stored: %+v", all)
	}
}

// Visibility names paired machines: "local" is not one (every session that
// is not private is visible to the chats on this machine).
func TestParseVisibilityRefusesLocal(t *testing.T) {
	ctx := context.Background()
	f := newPeerFixture(t)
	f.svc = NewPeerService(LocalPeers{PeerStore: f.peers}, f.slot, f.out, f.audit, core.NewFakeClock(testEpoch))
	for _, v := range []string{"peers:local", "peers:gpu-box,local", "peers:" + string(core.LocalB)} {
		if _, err := ParseVisibility(ctx, v, f.svc); !errors.Is(err, ErrBadVisibility) {
			t.Errorf("ParseVisibility(%q): %v", v, err)
		}
	}
	if v, err := ParseVisibility(ctx, "peers:gpu-box", f.svc); err != nil || len(v.Peers) != 1 {
		t.Fatalf("peers:gpu-box = %+v, %v", v, err)
	}
}
