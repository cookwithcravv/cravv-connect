package api

import (
	"context"
	"encoding/json"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

func (h *handlers) registerPairing(s *ipc.Server) {
	approvable(s, ipc.MethodPairStart, h.pairStart, ipc.GateUnlock)
	approvable(s, ipc.MethodPairAwait, h.pairAwait, ipc.GateUnlock)
	approvable(s, ipc.MethodJoinStart, h.joinStart, ipc.GateUnlock)
	approvable(s, ipc.MethodPairFinalize, h.pairFinalize, ipc.GateUnlock)
}

func (h *handlers) pairStart(ctx context.Context, cs *ipc.ConnState, _ ipc.Empty) (any, error) {
	res, err := h.p.Pairing.Start(ctx, ipc.Authorized(ctx, cs))
	if err != nil {
		return nil, err
	}
	if ipc.Granted(ctx, cs) {
		// The approval covers waiting for the other machine, for this pairing.
		// How long that works is up to the pairing; this only has to outlast it.
		kills := h.p.Control.Kills()
		cs.AllowCalls(ipc.MethodPairAwait, func(canonical json.RawMessage) bool {
			var p ipc.PairAwaitParams
			return h.p.Control.Kills() == kills && json.Unmarshal(canonical, &p) == nil && p.PendingID == res.PendingID
		}, 2*core.RoomTTL)
	}
	return res, nil
}

func (h *handlers) pairAwait(ctx context.Context, _ *ipc.ConnState, p ipc.PairAwaitParams) (any, error) {
	if err := required("pending_id", p.PendingID); err != nil {
		return nil, err
	}
	return h.p.Pairing.Await(ctx, p.PendingID)
}

func (h *handlers) joinStart(ctx context.Context, cs *ipc.ConnState, p ipc.JoinStartParams) (any, error) {
	if err := required("code", p.Code); err != nil {
		return nil, err
	}
	return h.p.Pairing.Join(ctx, p.Code, ipc.Authorized(ctx, cs))
}

func (h *handlers) pairFinalize(ctx context.Context, cs *ipc.ConnState, p ipc.PairFinalizeParams) (any, error) {
	if err := required("pending_id", p.PendingID); err != nil {
		return nil, err
	}
	if err := validAlias(p.Alias); err != nil {
		return nil, err
	}
	alias, err := h.p.Pairing.Finalize(ctx, p.PendingID, p.Alias, ipc.Authorized(ctx, cs))
	if err != nil {
		return nil, err
	}
	return ipc.PairFinalizeResult{Alias: alias}, nil
}
