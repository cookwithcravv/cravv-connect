package api

import (
	"context"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

func (h *handlers) registerDiscovery(s *ipc.Server) {
	// machines is peer.list under its v2 name, with this machine first; both
	// reuse the status snapshot.
	s.Register(ipc.MethodMachines, ipc.Typed(h.machines), ipc.GateAllowWhenKilled)
	s.Register(ipc.MethodSessionsList, ipc.Typed(h.sessionsList), ipc.GateNone)
}

// machines lists this machine first, as "local": a chat links to another
// chat on it with local/<session>. Then the paired machines.
func (h *handlers) machines(ctx context.Context, _ *ipc.ConnState, _ ipc.Empty) (any, error) {
	st, err := h.p.Status.Status(ctx)
	if err != nil {
		return nil, err
	}
	peers := []ipc.PeerView{{Alias: core.LocalAlias, MachineID: st.MachineID, Online: true, Local: true}}
	peers = append(peers, st.Peers...)
	return ipc.PeerListResult{Peers: peers}, nil
}

// sessionsList lists what a machine lets this one see. The asking chat's
// own session is left out of "local".
func (h *handlers) sessionsList(ctx context.Context, cs *ipc.ConnState, p ipc.MachineParams) (any, error) {
	if err := required("machine", p.Machine); err != nil {
		return nil, err
	}
	return h.p.Discovery.Sessions(ctx, cs.Shared(), p.Machine)
}
