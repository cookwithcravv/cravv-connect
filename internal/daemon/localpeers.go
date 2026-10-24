package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

// Errors for the local machine (same-machine links).
var (
	// ErrLocalMachine is returned for an action that only applies to a
	// paired machine: "local" is this machine.
	ErrLocalMachine = errors.New("local is this machine: it cannot be paused, resumed, unpaired or renamed (use disconnect or the kill switch)")
	// ErrReservedAlias is returned when a paired machine would be named "local".
	ErrReservedAlias = errors.New(`the alias "local" is reserved for the chats on this machine: pick another`)
	// ErrSelfLink is returned when a session asks to link with itself.
	ErrSelfLink = errors.New("a session cannot link to itself: connect from another chat")
	// ErrLocalManaged is returned for a managed session offered to this machine.
	ErrLocalManaged = errors.New("managed sessions cannot be started on this machine from local: connect to a session another chat shared")
)

// LocalPeer is the synthetic record of a local peer: alias local, never
// paused, no identity key (nothing is ever sealed to it).
func LocalPeer(id core.MachineID) store.Peer {
	return store.Peer{MachineID: id, Alias: core.LocalAlias}
}

// isLocalName reports whether name addresses this machine: the alias
// "local" or one of the local peer IDs.
func isLocalName(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	return name == core.LocalAlias || core.IsLocal(core.MachineID(name))
}

// LocalPeers decorates a PeerStore with the two local peers. GetPeer finds
// them; they are never stored, listed, renamed or deleted, and no paired
// machine may take the alias "local".
type LocalPeers struct{ store.PeerStore }

// GetPeer returns the synthetic record for a local peer, else the stored one.
func (s LocalPeers) GetPeer(ctx context.Context, id core.MachineID) (store.Peer, error) {
	if core.IsLocal(id) {
		return LocalPeer(id), nil
	}
	return s.PeerStore.GetPeer(ctx, id)
}

// PutPeer refuses the local peers and the alias "local".
func (s LocalPeers) PutPeer(ctx context.Context, p store.Peer) error {
	if core.IsLocal(p.MachineID) {
		return ErrLocalMachine
	}
	if p.Alias == core.LocalAlias {
		return ErrReservedAlias
	}
	return s.PeerStore.PutPeer(ctx, p)
}

// DeletePeer refuses the local peers.
func (s LocalPeers) DeletePeer(ctx context.Context, id core.MachineID) error {
	if core.IsLocal(id) {
		return ErrLocalMachine
	}
	return s.PeerStore.DeletePeer(ctx, id)
}

// WithLocalPeers returns s with its peer methods decorated by LocalPeers.
func WithLocalPeers(s store.Store) store.Store {
	if _, ok := s.(localStore); ok {
		return s
	}
	return localStore{Store: s, peers: LocalPeers{PeerStore: s}}
}

type localStore struct {
	store.Store
	peers LocalPeers
}

func (s localStore) GetPeer(ctx context.Context, id core.MachineID) (store.Peer, error) {
	return s.peers.GetPeer(ctx, id)
}
func (s localStore) PutPeer(ctx context.Context, p store.Peer) error { return s.peers.PutPeer(ctx, p) }
func (s localStore) DeletePeer(ctx context.Context, id core.MachineID) error {
	return s.peers.DeletePeer(ctx, id)
}

// reservedAlias reports whether a cleaned alias is the one kept for this machine.
func reservedAlias(alias string) error {
	if alias == core.LocalAlias {
		return fmt.Errorf("alias %q: %w", alias, ErrReservedAlias)
	}
	return nil
}
