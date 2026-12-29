package app

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/auth"
	"github.com/cookwithcravv/cravv-connect/internal/config"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/daemon"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

// A second daemon (a sign-in entry that Windows runs late) must not mark the
// sessions of the running one as away. Only Windows claims the connection
// first; elsewhere the store is opened first, as before.
func TestSecondRunLeavesOpenSessionsAlone(t *testing.T) {
	ctx := context.Background()
	for _, claimFirst := range []bool{true, false} {
		paths := shortPaths(t)
		cfg := config.Defaults()
		cfg.RelayURL = "https://relay.test"
		if err := config.Save(paths, cfg); err != nil {
			t.Fatal(err)
		}
		built := 0
		build := func(o daemon.Options) (*daemon.Daemon, error) {
			built++
			o.Config.RelayURL = "" // no network
			o.Verifier, o.Username = auth.Fake{Password: "pw"}, "tester"
			o.IdentityStore = func(s store.SettingsStore) daemon.IdentityStore { return daemon.SettingsIdentityStore{Settings: s} }
			return daemon.New(o)
		}
		first, err := build(daemon.Options{Paths: paths, Config: cfg})
		if err != nil {
			t.Fatal(err)
		}
		ln, err := ipc.Listen(paths.Socket)
		if err != nil {
			t.Fatal(err)
		}
		go func() { // it answers, as a running daemon does
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				c.Close()
			}
		}()
		sh, err := first.Shared().Share(ctx, 1, daemon.ShareRequest{Agent: "claude", ProjectDir: "/p", Name: "lead"})
		if err != nil {
			t.Fatal(err)
		}
		err = run(ctx, paths, slog.New(slog.DiscardHandler), "v1", claimFirst, build)
		if !errors.Is(err, ipc.ErrAlreadyRunning) {
			t.Fatalf("claimFirst %v: second Run = %v", claimFirst, err)
		}
		rec, err := first.Shared().Get(ctx, sh.Session.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantBuilt, wantState := 1, core.SessionOpen
		if !claimFirst {
			wantBuilt, wantState = 2, core.SessionAway
		}
		if built != wantBuilt || rec.State != wantState {
			t.Errorf("claimFirst %v: built %d daemons, session %s", claimFirst, built, rec.State)
		}
		ln.Close()
		first.Close()
	}
}

// A daemon that cannot be built gives the connection back.
func TestRunReleasesTheClaimWhenBuildFails(t *testing.T) {
	paths := shortPaths(t)
	cfg := config.Defaults()
	cfg.RelayURL = "https://relay.test"
	if err := config.Save(paths, cfg); err != nil {
		t.Fatal(err)
	}
	broken := errors.New("broken store")
	err := run(context.Background(), paths, slog.New(slog.DiscardHandler), "v1", true,
		func(daemon.Options) (*daemon.Daemon, error) { return nil, broken })
	if !errors.Is(err, broken) {
		t.Fatal(err)
	}
	ln, err := ipc.Listen(paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
}
