package api

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

func (h *handlers) registerControl(s *ipc.Server) {
	s.Register(ipc.MethodKill, ipc.Typed(h.kill), ipc.GateAllowWhenKilled)
	approvable(s, ipc.MethodResume, h.resume, ipc.GateUnlock|ipc.GateAllowWhenKilled)
	approvable(s, ipc.MethodAllowPathAdd, h.allowPath, ipc.GateUnlock)
	// Resetting a compromised identity must not need a resume first (which
	// would reconnect with the old identity); it kills and stays killed.
	approvable(s, ipc.MethodResetIdentity, h.resetIdentity, ipc.GateUnlock|ipc.GateAllowWhenKilled)
	// Stopping the daemon cuts traffic off, like kill: agents may do it, no
	// password, also while killed. Starting it again needs no password either.
	s.Register(ipc.MethodDaemonShutdown, ipc.Typed(h.shutdown), ipc.GateAllowWhenKilled)
}

func (h *handlers) shutdown(context.Context, *ipc.ConnState, ipc.Empty) (any, error) {
	if h.p.Lifecycle == nil {
		return nil, fmt.Errorf("%w: this daemon cannot shut itself down", ipc.ErrBadRequest)
	}
	return nil, h.p.Lifecycle.Shutdown()
}

func (h *handlers) kill(ctx context.Context, _ *ipc.ConnState, _ ipc.Empty) (any, error) {
	return nil, h.p.Control.Kill(ctx)
}

func (h *handlers) resume(ctx context.Context, cs *ipc.ConnState, _ ipc.Empty) (any, error) {
	if ipc.Granted(ctx, cs) {
		return nil, h.p.Control.ResumeApproved(ctx, ipc.ApprovedTarget(ctx))
	}
	return nil, h.p.Control.Resume(ctx, ipc.Authorized(ctx, cs))
}

func (h *handlers) allowPath(ctx context.Context, cs *ipc.ConnState, p ipc.AllowPathParams) (any, error) {
	if err := absPath("path", p.Path); err != nil {
		return nil, err
	}
	if ipc.Granted(ctx, cs) { // p.Path is the folder the prompt showed
		return nil, h.p.Control.AddResolvedAllowPath(ctx, p.Path, true)
	}
	return nil, h.p.Control.AddAllowPath(ctx, filepath.Clean(p.Path), ipc.Authorized(ctx, cs))
}

func (h *handlers) resetIdentity(ctx context.Context, cs *ipc.ConnState, _ ipc.Empty) (any, error) {
	untold, err := h.p.Control.ResetIdentity(ctx, ipc.Authorized(ctx, cs))
	if err != nil {
		return nil, err
	}
	if untold == nil {
		untold = []string{}
	}
	return ipc.ResetIdentityResult{Untold: untold}, nil
}
