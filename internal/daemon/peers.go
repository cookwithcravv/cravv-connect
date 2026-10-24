package daemon

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/cookwithcravv/cravv-connect/internal/audit"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/store"
	"github.com/cookwithcravv/cravv-connect/internal/transport"
)

// Cut-off notes passed to PeerCutOffObserver (and shown to the peer in the
// updates of the tasks and files the cut-off ends).
const (
	CutOffPaused       = "peer paused"
	CutOffPausedByPeer = "paused by peer"
	CutOffUnpaired     = "peer unpaired"
)

// PeerService owns the local view of paired peers: aliases, pause, and unpair.
type PeerService struct {
	peers     store.PeerStore
	mailboxes MailboxProvider
	out       OutboxControl
	audit     audit.Logger
	clock     core.Clock

	mu          sync.Mutex
	pendingDeny map[core.MachineID]ed25519.PublicKey // removed peers to deny on next connect
	cutoffs     []PeerCutOffObserver
}

// NewPeerService wires a PeerService. out is normally the *Outbound.
func NewPeerService(peers store.PeerStore, mailboxes MailboxProvider, out OutboxControl, lg audit.Logger, clock core.Clock) *PeerService {
	return &PeerService{
		peers:       peers,
		mailboxes:   mailboxes,
		out:         out,
		audit:       lg,
		clock:       clock,
		pendingDeny: make(map[core.MachineID]ed25519.PublicKey),
	}
}

// AddCutOffObserver registers o to be told whenever a peer is paused or removed.
func (s *PeerService) AddCutOffObserver(o PeerCutOffObserver) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cutoffs = append(s.cutoffs, o)
}

// cutOff tells the observers; their errors never stop the pause or removal.
func (s *PeerService) cutOff(ctx context.Context, p store.Peer, reason string) error {
	s.mu.Lock()
	obs := append([]PeerCutOffObserver(nil), s.cutoffs...)
	s.mu.Unlock()
	var errs []error
	for _, o := range obs {
		errs = append(errs, o.PeerCutOff(ctx, p, reason))
	}
	return errors.Join(errs...)
}

// List returns every paired peer.
func (s *PeerService) List(ctx context.Context) ([]store.Peer, error) {
	return s.peers.ListPeers(ctx)
}

// Resolve parses "alias" or "alias/session" and returns the peer and the session part ("" for machine-wide).
// A full machine ID is accepted in place of the alias.
func (s *PeerService) Resolve(ctx context.Context, aliasOrAddr string) (store.Peer, string, error) {
	name, session, _ := strings.Cut(strings.TrimSpace(aliasOrAddr), "/")
	name = strings.ToLower(name)
	if name == "" {
		return store.Peer{}, "", fmt.Errorf("peer %q: %w", aliasOrAddr, core.ErrNotFound)
	}
	p, err := s.peers.GetPeerByAlias(ctx, name)
	if errors.Is(err, core.ErrNotFound) {
		p, err = s.peers.GetPeer(ctx, core.MachineID(name))
	}
	if err != nil {
		return store.Peer{}, "", fmt.Errorf("peer %q: %w", name, err)
	}
	return p, session, nil
}

// SetAlias renames a peer. The new alias is sanitized; it fails with ErrBadAlias when
// nothing usable remains and with store.ErrAliasTaken when another peer uses it.
func (s *PeerService) SetAlias(ctx context.Context, alias, newAlias string) error {
	p, err := s.resolvePaired(ctx, alias)
	if err != nil {
		return err
	}
	clean := SanitizeAlias(newAlias)
	if clean == "" {
		return ErrBadAlias
	}
	if err := reservedAlias(clean); err != nil {
		return err
	}
	p.Alias = clean
	return s.peers.PutPeer(ctx, p)
}

// resolvePaired is Resolve for an action on a paired machine: "local" (this
// machine) fails with ErrLocalMachine.
func (s *PeerService) resolvePaired(ctx context.Context, alias string) (store.Peer, error) {
	name, _, _ := strings.Cut(alias, "/")
	if isLocalName(name) {
		return store.Peer{}, ErrLocalMachine
	}
	p, _, err := s.Resolve(ctx, alias)
	return p, err
}

// Pause stops traffic with a peer in both directions. control.paused is sent (best effort)
// before the relay allow-list entry is removed. When offline, the deny happens on the next
// connect through SyncAllowList, because the peer record is marked Paused. The peer's
// tasks awaiting approval are rejected and its held files declined; the notices to the
// peer wait in the outbox until resume-peer. An error from that cleanup is returned after
// the pause took effect.
func (s *PeerService) Pause(ctx context.Context, alias string) error {
	p, err := s.resolvePaired(ctx, alias)
	if err != nil {
		return err
	}
	if p.Paused {
		return nil
	}
	_ = s.out.SendDirect(ctx, p, core.KindControlPaused, core.EmptyBody{})
	cutErr := s.cutOff(ctx, p, CutOffPaused)
	if err := s.out.Hold(ctx, p.MachineID); err != nil {
		return err
	}
	p.Paused = true
	if err := s.peers.PutPeer(ctx, p); err != nil {
		return err
	}
	if mb, ok := s.mailboxes.Mailbox(); ok {
		_ = mb.Deny(ctx, p.IK) // a failure is repaired by SyncAllowList on the next connect
	}
	s.record(audit.Event{Type: audit.EvPause, Peer: p.MachineID, Alias: p.Alias})
	return cutErr
}

// Resume undoes Pause: allow-list entry restored, held outbox released, control.resumed sent.
func (s *PeerService) Resume(ctx context.Context, alias string) error {
	p, err := s.resolvePaired(ctx, alias)
	if err != nil {
		return err
	}
	if !p.Paused {
		return nil
	}
	p.Paused = false
	if err := s.peers.PutPeer(ctx, p); err != nil {
		return err
	}
	if mb, ok := s.mailboxes.Mailbox(); ok {
		_ = mb.Allow(ctx, p.IK)
	}
	if _, err := s.out.SendEnvelope(ctx, p.MachineID, core.KindControlResumed, "", core.EmptyBody{}); err != nil {
		return err
	}
	if !p.PausedByPeer {
		if err := s.out.Release(ctx, p.MachineID); err != nil {
			return err
		}
	}
	s.record(audit.Event{Type: audit.EvResume, Peer: p.MachineID, Alias: p.Alias})
	return nil
}

// Unpair sends control.unpaired (best effort), removes the peer from the allow-list,
// and deletes the peer and its outbox. Pairing again needs a new bind code.
func (s *PeerService) Unpair(ctx context.Context, alias string) error {
	p, err := s.resolvePaired(ctx, alias)
	if err != nil {
		return err
	}
	_ = s.out.SendDirect(ctx, p, core.KindControlUnpaired, core.EmptyBody{})
	return s.remove(ctx, p, false)
}

// UnpairAll unpairs every peer the way Unpair does (a direct
// control.unpaired, best effort, then deny and delete) before an identity
// reset. It returns the aliases of the peers the notice did not reach
// (this machine was offline or killed, or the relay refused it): those
// still list this machine until their human unpairs it. Every peer is
// removed even when another fails; the errors are joined.
func (s *PeerService) UnpairAll(ctx context.Context) (untold []string, err error) {
	peers, err := s.peers.ListPeers(ctx)
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, p := range peers {
		if s.out.SendDirect(ctx, p, core.KindControlUnpaired, core.EmptyBody{}) != nil {
			untold = append(untold, p.Alias)
		}
		errs = append(errs, s.remove(ctx, p, false))
	}
	return untold, errors.Join(errs...)
}

// RemoveByPeer handles a control.unpaired from the peer itself: same cleanup as Unpair, no notice back.
func (s *PeerService) RemoveByPeer(ctx context.Context, id core.MachineID) error {
	if core.IsLocal(id) {
		return nil // this machine never unpairs itself
	}
	p, err := s.peers.GetPeer(ctx, id)
	if errors.Is(err, core.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.remove(ctx, p, true)
}

func (s *PeerService) remove(ctx context.Context, p store.Peer, byPeer bool) error {
	cutErr := s.cutOff(ctx, p, CutOffUnpaired)
	denied := false
	if mb, ok := s.mailboxes.Mailbox(); ok {
		denied = mb.Deny(ctx, p.IK) == nil
	}
	if !denied {
		s.mu.Lock()
		s.pendingDeny[p.MachineID] = p.IK
		s.mu.Unlock()
	}
	if err := s.out.Forget(ctx, p.MachineID); err != nil {
		return err
	}
	if err := s.peers.DeletePeer(ctx, p.MachineID); err != nil {
		return err
	}
	s.record(audit.Event{Type: audit.EvUnpair, Peer: p.MachineID, Alias: p.Alias,
		Detail: map[string]any{"by_peer": byPeer}})
	return cutErr
}

// MarkPausedByPeer records that the peer paused (true) or resumed (false) us.
// Pausing also holds our outbox for that peer; releasing is the caller's job (Outbound.Release).
func (s *PeerService) MarkPausedByPeer(ctx context.Context, id core.MachineID, paused bool) error {
	if core.IsLocal(id) {
		return nil // local peers are never paused
	}
	p, err := s.peers.GetPeer(ctx, id)
	if err != nil {
		return err
	}
	if paused {
		if err := s.out.Hold(ctx, id); err != nil {
			return err
		}
	}
	if p.PausedByPeer == paused {
		return nil
	}
	p.PausedByPeer = paused
	if err := s.peers.PutPeer(ctx, p); err != nil {
		return err
	}
	if paused {
		return s.cutOff(ctx, p, CutOffPausedByPeer) // links close on a pause by either side
	}
	return nil
}

// SyncAllowList makes the relay allow-list match local state. Call it on every connect.
func (s *PeerService) SyncAllowList(ctx context.Context, mb transport.Mailbox) error {
	peers, err := s.peers.ListPeers(ctx)
	if err != nil {
		return err
	}
	var errs []error
	current := make(map[core.MachineID]bool, len(peers))
	for _, p := range peers {
		current[p.MachineID] = true
		if p.Paused {
			errs = append(errs, mb.Deny(ctx, p.IK))
		} else {
			errs = append(errs, mb.Allow(ctx, p.IK))
		}
	}
	s.mu.Lock()
	pending := make(map[core.MachineID]ed25519.PublicKey, len(s.pendingDeny))
	for id, ik := range s.pendingDeny {
		pending[id] = ik
	}
	s.mu.Unlock()
	for id, ik := range pending {
		if current[id] { // paired again since the unpair: the loop above already allowed it
			s.mu.Lock()
			delete(s.pendingDeny, id)
			s.mu.Unlock()
			continue
		}
		if err := mb.Deny(ctx, ik); err != nil {
			errs = append(errs, err)
			continue
		}
		s.mu.Lock()
		delete(s.pendingDeny, id)
		s.mu.Unlock()
	}
	return errors.Join(errs...)
}

func (s *PeerService) record(e audit.Event) {
	if e.TS.IsZero() {
		e.TS = s.clock.Now()
	}
	_ = s.audit.Record(e)
}
