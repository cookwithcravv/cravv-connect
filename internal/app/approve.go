package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cookwithcravv/cravv-connect/internal/api"
	"github.com/cookwithcravv/cravv-connect/internal/bindcode"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/daemon"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

// maxPromptText is the most of a task, note or path that a Windows Hello
// prompt shows, in characters. Longer text is refused, never cut: the part
// after the cut could be the harmful one.
const maxPromptText = 280

// ErrHelloTooLong refuses a prompt that could not show everything.
var ErrHelloTooLong = errors.New("Windows Hello cannot show all of this: use the password")

// approvals adapts the daemon to api.ApprovalPort.
type approvals struct{ d *daemon.Daemon }

func (a approvals) Available() bool { return a.d.Approvals().Available() }
func (a approvals) Start(conn uint64, method, text string, onApprove func() error) (string, string, error) {
	return a.d.Approvals().Start(conn, method, text, onApprove)
}
func (a approvals) Wait(ctx context.Context, conn uint64, id string) error {
	return a.d.Approvals().Wait(ctx, conn, id)
}
func (a approvals) ConnClosed(conn uint64) { a.d.Approvals().ConnClosed(conn) }

// describers builds the prompt of each method that can be approved. A
// method that is not here cannot be.
var describers = map[string]func(approvals, context.Context, json.RawMessage) (api.Approval, error){
	ipc.MethodPairStart: fixed("Pair this PC with another machine."),
	// Denying what is listed needs nothing further, so the prompt says it.
	ipc.MethodApprovalsList:   fixed("Show the tasks that wait for your approval, and let you deny them."),
	ipc.MethodResume:          fixed("Turn off the kill switch, so paired machines can reach this PC again."),
	ipc.MethodResetIdentity:   fixed("Reset the identity of this PC. This unpairs every machine and cannot be undone."),
	ipc.MethodJoinStart:       describer(approvals.joinStart),
	ipc.MethodPairFinalize:    describer(approvals.pairFinalize),
	ipc.MethodApprovalsDecide: describer(approvals.taskDecide),
	ipc.MethodLinkDecide:      describer(approvals.linkDecide),
	ipc.MethodLinkPermit:      describer(approvals.linkPermit),
	ipc.MethodLinkConnectAs:   describer(approvals.connectAs),
	ipc.MethodAllowPathAdd:    describer(approvals.allowPath),
}

// Describe says what a call would do. The text comes from the daemon's own
// records. Everything a peer or a client chose is either checked to be a
// plain name or shown in quotes it cannot close.
func (a approvals) Describe(ctx context.Context, method string, canonical json.RawMessage) (api.Approval, error) {
	f, ok := describers[method]
	if !ok {
		return api.Approval{}, fmt.Errorf("%w: %q cannot be approved with Windows Hello", ipc.ErrBadRequest, method)
	}
	return f(a, ctx, canonical)
}

func fixed(text string) func(approvals, context.Context, json.RawMessage) (api.Approval, error) {
	return func(_ approvals, _ context.Context, canonical json.RawMessage) (api.Approval, error) {
		return api.Approval{Text: text, Params: canonical}, nil
	}
}

// describer decodes the params for f, which returns the text and the params
// the call is to run with.
func describer[P any](f func(approvals, context.Context, P) (string, P, error)) func(approvals, context.Context, json.RawMessage) (api.Approval, error) {
	return func(a approvals, ctx context.Context, canonical json.RawMessage) (api.Approval, error) {
		var p P
		if err := json.Unmarshal(canonical, &p); err != nil {
			return api.Approval{}, fmt.Errorf("%w: invalid params: %v", ipc.ErrBadRequest, err)
		}
		text, p, err := f(a, ctx, p)
		if err != nil {
			return api.Approval{}, err
		}
		params, err := json.Marshal(p)
		return api.Approval{Text: text, Params: params}, err
	}
}

// remote names the other end of a link by the user's name for the machine,
// its session, and the machine's ID. The ID is what counts: peer.alias needs
// no password, so a program could give one machine the name of another.
func (a approvals) remote(ctx context.Context, id core.MachineID, session string) (string, error) {
	p, _, err := a.d.Peers().Resolve(ctx, string(id))
	if core.IsLocal(id) {
		p, err = daemon.LocalPeer(id), nil
	}
	if err != nil {
		return "", err
	}
	if !plainTarget(session) {
		return "", ErrHelloTooLong
	}
	if core.IsLocal(id) {
		return fmt.Sprintf("%s/%s (this machine)", p.Alias, session), nil
	}
	return fmt.Sprintf("%s/%s (machine %s)", p.Alias, session, id.Short()), nil
}

// plainTarget reports whether s is a session name or new:<offer label>.
func plainTarget(s string) bool {
	return core.ValidSessionName(strings.TrimPrefix(s, "new:"))
}

// localSession returns the name of this machine's session with this ID.
func (a approvals) localSession(ctx context.Context, id string) (string, error) {
	s, err := a.d.Shared().Get(ctx, id)
	if err != nil {
		return "", err
	}
	if !core.ValidSessionName(s.Name) {
		return "", ErrHelloTooLong
	}
	return s.Name, nil
}

// may says what a level lets the other side do here.
var may = map[core.Permission]string{
	core.PermMessages:  "it can send messages and files here",
	core.PermTasksAsk:  "it can send tasks here, and each one waits for your approval",
	core.PermTasksAuto: "it can run tasks here without asking",
}

func (a approvals) joinStart(_ context.Context, p ipc.JoinStartParams) (string, ipc.JoinStartParams, error) {
	code, err := bindcode.Parse(p.Code)
	if err != nil {
		return "", p, fmt.Errorf("%w: %w", ipc.ErrBadRequest, err)
	}
	p.Code = code.String()
	return "Pair this PC with the machine that shows the code " + p.Code + ".", p, nil
}

func (a approvals) pairFinalize(_ context.Context, p ipc.PairFinalizeParams) (string, ipc.PairFinalizeParams, error) {
	if p.Alias == "" || daemon.SanitizeAlias(p.Alias) != p.Alias {
		return "", p, daemon.ErrBadAlias
	}
	m, err := a.d.Pairing().Proposal(p.PendingID)
	if err != nil {
		return "", p, err
	}
	return finalizeText(m.MachineID, p.Alias), p, nil
}

func finalizeText(id core.MachineID, alias string) string {
	return fmt.Sprintf("Finish pairing. Trust machine %s and call it %q.", id.Short(), alias)
}

func (a approvals) taskDecide(ctx context.Context, p ipc.ApprovalsDecideParams) (string, ipc.ApprovalsDecideParams, error) {
	t, l, err := a.d.Tasks().Held(ctx, p.TaskID)
	if err != nil {
		return "", p, err
	}
	from, err := a.remote(ctx, t.Peer, l.RemoteName)
	if err != nil {
		return "", p, err
	}
	if !p.Approve { // nothing runs, so its text does not matter
		return "Deny a task from " + from + ".", p, nil
	}
	if l.State != store.LinkActive {
		return "", p, fmt.Errorf("task %s: %w", t.ID, core.ErrLinkClosed)
	}
	session, err := a.localSession(ctx, t.ToSession)
	if err != nil {
		return "", p, err
	}
	text, err := quoteText(t.Instructions)
	if err != nil {
		return "", p, err
	}
	files := ""
	if n := len(t.Files); n > 0 {
		files = fmt.Sprintf(" It comes with files: %d.", n)
	}
	return fmt.Sprintf("Let your session %q carry out a task from %s.%s The task says: %s.", session, from, files, text), p, nil
}

func (a approvals) linkDecide(ctx context.Context, p ipc.LinkDecideParams) (string, ipc.LinkDecideParams, error) {
	if !p.Accept {
		return "", p, fmt.Errorf("%w: rejecting a link needs no approval", ipc.ErrBadRequest)
	}
	l, err := a.d.Links().Get(ctx, p.Link)
	if err != nil {
		return "", p, err
	}
	if l.Direction != store.LinkInbound || l.State != store.LinkPending {
		return "", p, fmt.Errorf("link %d is not waiting for a decision: %w", l.Num, core.ErrBadTransition)
	}
	perm := l.Proposed
	if p.Permission != "" {
		if perm, err = permission(p.Permission); err != nil {
			return "", p, err
		}
	}
	if !perm.Valid() || l.Proposed.Below(perm) {
		return "", p, daemon.ErrBadPermission
	}
	from, err := a.remote(ctx, l.Peer, l.RemoteName)
	if err != nil {
		return "", p, err
	}
	session, err := a.localSession(ctx, l.Session)
	if err != nil {
		return "", p, err
	}
	p.Permission = string(perm)
	return fmt.Sprintf("Accept link %d from %s to your session %q at %s: %s.", l.Num, from, session, perm, may[perm]), p, nil
}

func (a approvals) linkPermit(ctx context.Context, p ipc.LinkPermissionParams) (string, ipc.LinkPermissionParams, error) {
	perm, err := permission(p.Permission)
	if err != nil {
		return "", p, err
	}
	l, err := a.d.Links().Active(ctx, "", p.Link)
	if err != nil {
		return "", p, err
	}
	who, err := a.remote(ctx, l.Peer, l.RemoteName)
	if err != nil {
		return "", p, err
	}
	p.Permission = string(perm)
	return fmt.Sprintf("Let %s use link %d at %s: %s.", who, l.Num, perm, may[perm]), p, nil
}

func (a approvals) connectAs(ctx context.Context, p ipc.LinkConnectAsParams) (string, ipc.LinkConnectAsParams, error) {
	perm, err := permission(p.Permission)
	if err != nil {
		return "", p, err
	}
	machine, remote, ok := strings.Cut(strings.TrimSpace(p.Target), "/")
	if !ok || !plainTarget(remote) {
		return "", p, daemon.ErrBadTarget
	}
	if !core.ValidSessionName(p.Session) {
		return "", p, daemon.ErrBadSessionName
	}
	if _, err := (localSessions{a.d}).OpenByName(ctx, p.Session); err != nil {
		return "", p, err
	}
	id := core.MachineID(strings.ToLower(strings.TrimSpace(machine)))
	if id == core.LocalAlias || core.IsLocal(id) {
		id = core.LocalB
		p.Target = core.LocalAlias + "/" + remote
	} else {
		peer, _, err := a.d.Peers().Resolve(ctx, machine)
		if err != nil {
			return "", p, err
		}
		id = peer.MachineID
		// The ID, not the alias: a rename in between cannot redirect the call.
		p.Target = string(id) + "/" + remote
	}
	to, err := a.remote(ctx, id, remote)
	if err != nil {
		return "", p, err
	}
	note := ""
	if p.Note != "" {
		text, err := quoteText(p.Note)
		if err != nil {
			return "", p, err
		}
		note = " Your note to it says: " + text + "."
	}
	p.Permission = string(perm)
	return fmt.Sprintf("Ask %s for a link to your session %q, to use it at %s. It can then send messages and files here.%s", to, p.Session, perm, note), p, nil
}

func (a approvals) allowPath(_ context.Context, p ipc.AllowPathParams) (string, ipc.AllowPathParams, error) {
	if !filepath.IsAbs(p.Path) {
		return "", p, fmt.Errorf("%w: path must be an absolute path", ipc.ErrBadRequest)
	}
	folder, err := a.d.AllowPaths().Resolve(filepath.Clean(p.Path))
	if err != nil {
		return "", p, err
	}
	// A path is shown exactly or not at all.
	if utf8.RuneCountInString(folder) > maxPromptText || strings.Contains(folder, `"`) || strings.ContainsFunc(folder, func(r rune) bool { return r != ' ' && !visible(r) }) || !utf8.ValidString(folder) {
		return "", p, ErrHelloTooLong
	}
	p.Path = folder
	return `Let every chat on this PC send files from the folder "` + folder + `".`, p, nil
}

// quoteText puts text somebody else wrote on one line, in quotes it cannot
// close. It refuses text that is too long, and text with characters a person
// cannot see: the agent would still read them.
func quoteText(s string) (string, error) {
	line := strings.Join(strings.Fields(s), " ")
	if !utf8.ValidString(s) || utf8.RuneCountInString(line) > maxPromptText ||
		strings.ContainsFunc(line, func(r rune) bool { return r != ' ' && !visible(r) }) {
		return "", ErrHelloTooLong
	}
	return `"` + strings.NewReplacer(`"`, "'", "\u201c", "'", "\u201d", "'").Replace(line) + `"`, nil
}

// visible reports whether r shows as something. U+FE0F only makes the
// character before it an emoji; the other variation selectors, and the
// characters Unicode wants ignored, can carry text nobody sees.
func visible(r rune) bool {
	switch {
	case r == 0xFE0F:
		return true
	case r == 0x2800, r == utf8.RuneError: // blank Braille; not decodable
		return false
	case unicode.In(r, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point):
		return false
	}
	return unicode.IsPrint(r)
}
