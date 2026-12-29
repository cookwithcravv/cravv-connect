package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cookwithcravv/cravv-connect/internal/auth"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
	"github.com/cookwithcravv/cravv-connect/internal/present"
)

const (
	passwordPrompt = "Login password for this machine: "
	// Many people sign in to Windows with a PIN and take it for the password.
	windowsPasswordPrompt = "Windows password (not your PIN): "
)

// maxPasswordTries bounds retries in one command; the daemon's lockout still
// applies across commands. Windows has its own (unlockOnWindows).
const maxPasswordTries = 3

// addPIN says where Windows Hello is set up, as the end of a sentence.
const addPIN = "add a PIN in Windows under Settings, Accounts, Sign-in options."

// asksPerson says what a gated command does first, for its help text.
func asksPerson(env *Env) string {
	if env.goos() == "windows" {
		return "asks for Windows Hello or your password"
	}
	return "asks for your password"
}

// passwordError is why the daemon did not accept a password on Windows.
type passwordError struct {
	err error
	msg string // what to say instead of err; empty for err itself
}

func (e *passwordError) Error() string {
	if e.msg != "" {
		return e.msg
	}
	return e.err.Error()
}

func (e *passwordError) Unwrap() error { return e.err }

// unlock asks for the login password and unlocks this connection.
func unlock(ctx context.Context, env *Env, c Caller) error {
	if env.goos() == "windows" {
		return unlockOnWindows(ctx, env, c)
	}
	for try := 1; ; try++ {
		pw, err := env.Prompt.Password(passwordPrompt)
		if err != nil {
			return err
		}
		err = c.Call(ctx, ipc.MethodAuthUnlock, ipc.UnlockParams{Password: pw}, nil)
		if err == nil {
			return nil
		}
		if !errors.Is(err, core.ErrBadPassword) || try == maxPasswordTries {
			return err
		}
		fmt.Fprintln(env.Stderr, "Incorrect password, try again.")
	}
}

// unlockOnWindows is unlock with the daemon's limit on Windows: it stops when
// the daemon does, and says so before the last try. Wrong passwords of earlier
// commands count for the daemon as well, so the lock can come sooner.
func unlockOnWindows(ctx context.Context, env *Env, c Caller) error {
	tries, lock := auth.LimitsOn("windows")
	minutes := int(lock.Minutes())
	for left := tries - 1; ; left-- {
		pw, err := env.Prompt.Password(windowsPasswordPrompt)
		if err != nil {
			return err
		}
		if pw == "" { // no wrong password: the daemon would not count it either
			return &passwordError{auth.ErrEmptyPassword, "No password given."}
		}
		err = c.Call(ctx, ipc.MethodAuthUnlock, ipc.UnlockParams{Password: pw}, nil)
		var refused *ipc.RemoteError
		switch wrong := errors.Is(err, core.ErrBadPassword); {
		case err == nil:
			return nil
		case errors.Is(err, core.ErrLocked), wrong && left == 0:
			return &passwordError{err, fmt.Sprintf("too many wrong passwords: no password is accepted until %d minutes after the last wrong one. "+
				"Windows Hello still works if it is set up", minutes)}
		case wrong && left == 1:
			fmt.Fprintf(env.Stderr, "Incorrect password. After one more wrong password, no password is accepted for %d minutes.\n", minutes)
		case wrong:
			fmt.Fprintln(env.Stderr, "Incorrect password, try again.")
		case errors.As(err, &refused):
			return &passwordError{err: err}
		default:
			return err
		}
	}
}

// gated makes one call. If the daemon says a person must allow it, it asks
// them, with Windows Hello or for the login password, and makes the call
// again. Commands never ask for something the daemon does not need (for
// example, when rejecting a link request).
func gated(ctx context.Context, env *Env, c Caller, method string, params, result any) error {
	err := c.Call(ctx, method, params, result)
	if !errors.Is(err, core.ErrAuthRequired) {
		return err
	}
	approved, err := askHello(ctx, env, c, method, params)
	if err != nil {
		return err
	}
	if !approved {
		if err := unlock(ctx, env, c); err != nil {
			return err
		}
	}
	return c.Call(ctx, method, params, result)
}

// passwordInstead has the kinds of error after which the password is the way
// on, with what the person is told. What to say about hello_too_long depends
// on the call (present.HelloTooLong). Any other error is about the call itself.
var passwordInstead = map[string]string{
	ipc.KindHelloUnavailable: "Windows Hello is not set up or not available here. To set it up, " + addPIN + " On some PCs only the password works.",
	ipc.KindHelloCancelled:   "The Windows Hello prompt was not approved. Use your password instead.",
	ipc.KindHelloBlocked:     "Too many Windows Hello prompts were not approved, so there are none for up to 15 minutes. Use your password instead.",
	ipc.KindHelloBusy:        "Another Windows Hello prompt is open or was just closed. If a Windows Hello prompt is open now, cancel it. It is not yours. Use your password instead.",
}

// askHello asks for one approval of exactly this call with Windows Hello. It
// reports false when the password has to do instead. It starts no prompt
// unless a person's console can show them the prompt's number: only the
// number tells their own prompt from one that another program caused.
func askHello(ctx context.Context, env *Env, c Caller, method string, params any) (bool, error) {
	// pair.await is allowed by the approval of pair.start and has none.
	if env.goos() != "windows" || env.Console == nil || method == ipc.MethodPairAwait {
		return false, nil
	}
	con, err := env.Console()
	if err != nil {
		return false, nil // the password prompt says what is missing
	}
	defer con.Close()
	if params == nil {
		params = ipc.Empty{}
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return false, err
	}
	var r ipc.ApprovalStartResult
	err = c.Call(ctx, ipc.MethodApprovalStart, ipc.ApprovalStartParams{Method: method, Params: raw}, &r)
	if err == nil {
		if _, werr := fmt.Fprintf(con, "Approve in the Windows Hello prompt. It must show the number %s.\n", terminalSafe(r.Number)); werr != nil {
			// The person cannot tell this prompt from another one: take it back.
			// If even that fails, so will the password on this connection.
			_ = c.Call(ctx, ipc.MethodApprovalCancel, ipc.ApprovalWaitParams{ID: r.ID}, nil)
			return false, nil
		}
		err = c.Call(ctx, ipc.MethodApprovalWait, ipc.ApprovalWaitParams{ID: r.ID}, nil)
	}
	if err == nil {
		return true, nil
	}
	if ipc.IsKind(err, ipc.KindHelloTooLong) {
		fmt.Fprintln(con, present.HelloTooLong(method, "cravv-connect approvals"))
		return false, nil
	}
	for kind, why := range passwordInstead {
		if ipc.IsKind(err, kind) {
			fmt.Fprintln(con, why)
			return false, nil
		}
	}
	return false, err
}

// connect dials the daemon.
func connect(ctx context.Context, env *Env) (Caller, error) {
	return env.Dial(ctx)
}
