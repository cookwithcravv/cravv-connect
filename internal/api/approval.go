package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/hello"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

// ErrApprovalChanged refuses an approved call that would no longer do what
// the prompt said.
var ErrApprovalChanged = errors.New("what you approved has changed since: start again")

// approvable registers a method whose calls can be approved one at a time.
// Its params type is the one the handler decodes into, by construction.
func approvable[P any](s *ipc.Server, method string, fn func(context.Context, *ipc.ConnState, P) (any, error), gate ipc.Gate) {
	s.Register(method, ipc.Typed(fn), gate)
	s.RegisterApprovable(method, func() any { return new(P) })
}

func (h *handlers) registerApproval(s *ipc.Server) {
	// While killed too: resume and reset_identity can be approved then.
	s.Register(ipc.MethodApprovalStart, ipc.Typed(h.approvalStart(s)), ipc.GateAllowWhenKilled)
	s.Register(ipc.MethodApprovalWait, ipc.Typed(h.approvalWait), ipc.GateAllowWhenKilled)
}

// approvalStart asks the person about one call this connection is going to
// make. The prompt, the grant and the call itself all come from the same
// canonical params.
func (h *handlers) approvalStart(s *ipc.Server) func(context.Context, *ipc.ConnState, ipc.ApprovalStartParams) (any, error) {
	return func(ctx context.Context, cs *ipc.ConnState, p ipc.ApprovalStartParams) (any, error) {
		if h.p.Approval == nil || !h.p.Approval.Available() {
			return nil, hello.ErrUnavailable
		}
		if err := humanOnly(cs); err != nil {
			return nil, err
		}
		canonical, err := s.CanonicalStrict(p.Method, p.Params)
		if err != nil {
			return nil, err
		}
		// Nobody should be asked about a call that will be refused anyway.
		if h.p.Control.Killed() && s.Methods()[p.Method]&ipc.GateAllowWhenKilled == 0 {
			return nil, core.ErrKilled
		}
		shown, err := h.p.Approval.Describe(ctx, p.Method, canonical)
		if err != nil {
			return nil, err
		}
		// The world may move between the prompt and the call: a link closes, a
		// machine gets another name, a folder becomes a link to another one.
		recheck := func(ctx context.Context) (json.RawMessage, error) {
			now, err := h.p.Approval.Describe(ctx, p.Method, canonical)
			if err != nil {
				return nil, err
			}
			if now.Text != shown.Text || !bytes.Equal(now.Params, shown.Params) {
				return nil, ErrApprovalChanged
			}
			return now.Params, nil
		}
		id, number, err := h.p.Approval.Start(cs.ID(), p.Method, shown.Text, func() error {
			cs.Grant(p.Method, canonical, recheck, ipc.GrantTTL)
			return nil
		})
		if err != nil {
			return nil, err
		}
		// Runs after this handler even if the connection is closing already.
		cs.OnClose(func() { h.p.Approval.ConnClosed(cs.ID()) })
		return ipc.ApprovalStartResult{ID: id, Number: number}, nil
	}
}

func (h *handlers) approvalWait(ctx context.Context, cs *ipc.ConnState, p ipc.ApprovalWaitParams) (any, error) {
	if h.p.Approval == nil {
		return nil, hello.ErrUnavailable
	}
	return nil, h.p.Approval.Wait(ctx, cs.ID(), p.ID)
}
