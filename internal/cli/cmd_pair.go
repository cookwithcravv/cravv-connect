package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/cookwithcravv/cravv-connect/internal/daemon"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
	"github.com/spf13/cobra"
)

func init() {
	Register(newPairCmd)
	Register(newJoinCmd)
}

func newPairCmd(env *Env) *cobra.Command {
	var noQR bool
	cmd := &cobra.Command{
		Use:   "pair",
		Short: "Create a one-time join code for another machine (" + asksPerson(env) + ")",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			c, err := connect(ctx, env)
			if err != nil {
				return err
			}
			defer c.Close()
			return pairNow(ctx, env, c, !noQR)
		},
	}
	cmd.Flags().BoolVar(&noQR, "no-qr", false, "do not draw the QR code")
	return cmd
}

func newJoinCmd(env *Env) *cobra.Command {
	return &cobra.Command{
		Use:   "join <code>",
		Short: "Join another machine using its join code or bind code (" + asksPerson(env) + ")",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, err := connect(ctx, env)
			if err != nil {
				return err
			}
			defer c.Close()
			code, err := joinBindCode(ctx, c, args[0])
			if err != nil {
				return err
			}
			return joinNow(ctx, env, c, code)
		},
	}
}

// joinNow joins with a bind code and asks for the other machine's local name.
func joinNow(ctx context.Context, env *Env, c Caller, code string) error {
	var pending ipc.PendingPeerResult
	if err := gated(ctx, env, c, ipc.MethodJoinStart, ipc.JoinStartParams{Code: code}, &pending); err != nil {
		return err
	}
	return finalizePeer(ctx, env, c, pending)
}

// pairNow creates a bind code, shows it as a join code (and QR code when qr
// is set), waits for the other machine and asks for its local name.
func pairNow(ctx context.Context, env *Env, c Caller, qr bool) error {
	var start ipc.PairStartResult
	if err := gated(ctx, env, c, ipc.MethodPairStart, nil, &start); err != nil {
		return err
	}
	w := env.Stdout
	if err := printPairingCode(w, daemonRelay(ctx, c), start.Code, qr); err != nil {
		return err
	}
	fmt.Fprintln(w, "Waiting for the other machine...")
	var pending ipc.PendingPeerResult
	if err := gated(ctx, env, c, ipc.MethodPairAwait, ipc.PairAwaitParams{PendingID: start.PendingID}, &pending); err != nil {
		return err
	}
	return finalizePeer(ctx, env, c, pending)
}

// finalizePeer asks the human for a local alias. Pairing lets the two
// machines discover shared sessions and ask for links; each link is decided
// on its own.
func finalizePeer(ctx context.Context, env *Env, c Caller, p ipc.PendingPeerResult) error {
	w := env.Stdout
	fmt.Fprintf(w, "Connected to machine %s.\n", terminalSafe(shortID(string(p.MachineID))))
	var alias string
	for {
		var err error
		if alias, err = env.Prompt.Line("Local name for this peer", suggestAlias(p.SuggestedName)); err != nil {
			return err
		}
		why := aliasProblem(ctx, env, c, alias, p.MachineID)
		if why == "" {
			break
		}
		fmt.Fprintln(env.Stderr, why)
	}
	var res ipc.PairFinalizeResult
	if err := gated(ctx, env, c, ipc.MethodPairFinalize, ipc.PairFinalizeParams{PendingID: p.PendingID, Alias: alias}, &res); err != nil {
		return err
	}
	fmt.Fprintf(w, "Paired with %s. Its sessions can now ask to link with yours; you decide each link.\n", terminalSafe(res.Alias))
	fmt.Fprintf(w, "Machine ID: %s\n", terminalSafe(string(p.MachineID)))
	return nil
}

// aliasProblem says why machineID cannot be called alias here, or "". Only
// Windows asks: there the daemon refuses such a name before it shows a prompt,
// which would end the command and waste the join code. The daemon decides in
// any case, so it does not matter here if the list of peers cannot be read.
func aliasProblem(ctx context.Context, env *Env, c Caller, alias, machineID string) string {
	if env.goos() != "windows" {
		return ""
	}
	if err := daemon.CheckAliasName(alias); errors.Is(err, daemon.ErrReservedAlias) {
		return fmt.Sprintf("%q means this PC. Pick another name.", alias)
	} else if err != nil {
		return "A name has 1 to 24 characters of a-z, 0-9 and -, with a letter or digit on both sides of every -. Pick another name."
	}
	var r ipc.PeerListResult
	if err := c.Call(ctx, ipc.MethodPeerList, nil, &r); err != nil {
		return ""
	}
	for _, p := range r.Peers {
		if p.Alias == alias && p.MachineID != machineID {
			return fmt.Sprintf("Another machine is called %q already. Pick another name.", alias)
		}
	}
	return ""
}
