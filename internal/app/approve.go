package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cookwithcravv/cravv-connect/internal/api"
	"github.com/cookwithcravv/cravv-connect/internal/approve"
	"github.com/cookwithcravv/cravv-connect/internal/bindcode"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/daemon"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

// maxAtEnd is the longest text of somebody else a prompt shows, in
// characters. The whole prompt has a limit of its own (approve.MaxPrompt).
const maxAtEnd = 280

// upToTheEnd introduces that text. Nothing follows it, so the text needs no
// quotes, and whatever it says stands behind these words of ours.
const upToTheEnd = ", up to the end of this prompt: "

// approvals adapts the daemon to api.ApprovalPort.
type approvals struct{ d *daemon.Daemon }

func (a approvals) Available() bool { return a.d.Approvals().Available() }
func (a approvals) Start(conn uint64, method, text string, onApprove func() error) (string, string, error) {
	return a.d.Approvals().Start(conn, method, text, onApprove)
}
func (a approvals) Wait(ctx context.Context, conn uint64, id string) error {
	return a.d.Approvals().Wait(ctx, conn, id)
}
func (a approvals) Cancel(ctx context.Context, conn uint64, id string) error {
	return a.d.Approvals().Cancel(ctx, conn, id)
}
func (a approvals) ConnClosed(conn uint64) { a.d.Approvals().ConnClosed(conn) }

// describers builds the prompt of each method that can be approved. A
// method that is not here cannot be.
var describers = map[string]func(approvals, context.Context, json.RawMessage) (api.Approval, error){
	ipc.MethodPairStart: fixed("Pair this PC with another machine."),
	// Denying what is listed needs nothing further, so the prompt says it.
	ipc.MethodApprovalsList:   fixed("Show the tasks that wait for your approval, and let you deny them."),
	ipc.MethodResetIdentity:   fixed("Reset the identity of this PC. This unpairs every machine and cannot be undone."),
	ipc.MethodResume:          approvals.resume,
	ipc.MethodJoinStart:       describer(approvals.joinStart),
	ipc.MethodPairFinalize:    describer(approvals.pairFinalize),
	ipc.MethodApprovalsDecide: describer(approvals.taskDecide),
	ipc.MethodLinkDecide:      describer(approvals.linkDecide),
	ipc.MethodLinkPermit:      describer(approvals.linkPermit),
	ipc.MethodLinkConnectAs:   describer(approvals.connectAs),
	ipc.MethodAllowPathAdd:    describer(approvals.allowPath),
}

// Describe says what a call would do. The text comes from the daemon's own
// records. Names a peer or a client chose stand in it only if they are plain
// names. Any other text of theirs comes last and runs to the end of the prompt,
// without quotes (upToTheEnd says so, atTheEnd checks it).
func (a approvals) Describe(ctx context.Context, method string, canonical json.RawMessage) (api.Approval, error) {
	f, ok := describers[method]
	if !ok {
		return api.Approval{}, fmt.Errorf("%w: %q cannot be approved with Windows Hello", ipc.ErrBadRequest, method)
	}
	d, err := f(a, ctx, canonical)
	if err == nil && !approve.Fits(d.Text) {
		return api.Approval{}, approve.ErrTooLong
	}
	return d, err
}

func fixed(text string) func(approvals, context.Context, json.RawMessage) (api.Approval, error) {
	return func(_ approvals, _ context.Context, canonical json.RawMessage) (api.Approval, error) {
		return api.Approval{Text: text, Params: canonical}, nil
	}
}

// said is a prompt's text and the ID of what it is about.
type said struct{ text, target string }

// resume can only be approved while there is something to resume, and the
// approval is for the kills so far: a later one stands.
func (a approvals) resume(_ context.Context, canonical json.RawMessage) (api.Approval, error) {
	kills := a.d.Kill().Kills() // read first: a kill after this is a later one
	if !a.d.Kill().Killed() {
		return api.Approval{}, fmt.Errorf("the kill switch is not on: %w", core.ErrBadTransition)
	}
	return api.Approval{
		Text:   "Turn off the kill switch, so paired machines can reach this PC again.",
		Params: canonical, Target: strconv.FormatUint(kills, 10),
	}, nil
}

// describer decodes the params for f, which returns the text and the params
// the call is to run with.
func describer[P any](f func(approvals, context.Context, P) (said, P, error)) func(approvals, context.Context, json.RawMessage) (api.Approval, error) {
	return func(a approvals, ctx context.Context, canonical json.RawMessage) (api.Approval, error) {
		var p P
		if err := json.Unmarshal(canonical, &p); err != nil {
			return api.Approval{}, fmt.Errorf("%w: invalid params: %v", ipc.ErrBadRequest, err)
		}
		t, p, err := f(a, ctx, p)
		if err != nil {
			return api.Approval{}, err
		}
		params, err := json.Marshal(p)
		return api.Approval{Text: t.text, Params: params, Target: t.target}, err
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
		return "", approve.ErrTooLong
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
		return "", approve.ErrTooLong
	}
	return s.Name, nil
}

// may says what a level lets the other side do here.
var may = map[core.Permission]string{
	core.PermMessages:  "it can send messages and files here",
	core.PermTasksAsk:  "it can send tasks here, and each one waits for your approval",
	core.PermTasksAuto: "it can run tasks here without asking",
}

func (a approvals) joinStart(_ context.Context, p ipc.JoinStartParams) (said, ipc.JoinStartParams, error) {
	code, err := bindcode.Parse(p.Code)
	if err != nil {
		return said{}, p, fmt.Errorf("%w: %w", ipc.ErrBadRequest, err)
	}
	p.Code = code.String()
	return said{text: "Pair this PC with the machine that shows the code " + p.Code + "."}, p, nil
}

func (a approvals) pairFinalize(ctx context.Context, p ipc.PairFinalizeParams) (said, ipc.PairFinalizeParams, error) {
	m, perr := a.d.Pairing().Proposal(p.PendingID)
	if err := a.d.Pairing().CheckAlias(ctx, p.Alias, m.MachineID); err != nil {
		return said{}, p, err
	}
	if perr != nil {
		return said{}, p, perr
	}
	return said{finalizeText(m.MachineID, p.Alias), string(m.MachineID)}, p, nil
}

func finalizeText(id core.MachineID, alias string) string {
	return fmt.Sprintf("Finish pairing. Trust machine %s and call it %q.", id.Short(), alias)
}

func (a approvals) taskDecide(ctx context.Context, p ipc.ApprovalsDecideParams) (said, ipc.ApprovalsDecideParams, error) {
	t, l, err := a.d.Tasks().Held(ctx, p.TaskID, p.Approve)
	if err != nil {
		return said{}, p, err
	}
	from, err := a.remote(ctx, t.Peer, l.RemoteName)
	if err != nil {
		return said{}, p, err
	}
	// The prompt may leave the files out, and line breaks around the text: the
	// hash stands for exactly this task.
	exact, err := json.Marshal([]any{t.Peer, l.ID, t.Instructions, t.Files})
	if err != nil {
		return said{}, p, err
	}
	target := fmt.Sprintf("%x", sha256.Sum256(exact))
	if !p.Approve { // nothing runs, so its text does not matter
		return said{"Deny a task from " + from + ".", target}, p, nil
	}
	session, err := a.localSession(ctx, t.ToSession)
	if err != nil {
		return said{}, p, err
	}
	text, err := taskText(from, l, session, t)
	return said{text, target}, p, err
}

// taskText asks whether a task may run.
func taskText(from string, l store.Link, session string, t store.Task) (string, error) {
	text, err := atTheEnd(t.Instructions)
	if err != nil {
		return "", err
	}
	action := fmt.Sprintf("Let a task from %s on link %d at %s run in your session %q.", from, l.Num, l.PermissionIn, session)
	text = " The task says" + upToTheEnd + text
	n := len(t.Files)
	if n == 0 {
		return action + text, nil
	}
	count := fmt.Sprintf(" It comes with %d files", n)
	if n == 1 {
		count = " It comes with 1 file"
	}
	if list, ok := fileList(t.Files); ok {
		if full := action + count + ": " + list + "." + text; approve.Fits(full) {
			return full, nil
		}
	}
	return action + count + ", not shown here." + text, nil
}

// acceptText asks whether to accept a link at perm.
func acceptText(from string, l store.Link, perm core.Permission, session string) string {
	return fmt.Sprintf("Accept %s on link %d at %s for your session %q: %s.", from, l.Num, perm, session, may[perm])
}

// fileList names files with their sizes, or fails when a name cannot be shown
// exactly. The names stand before the text of the task, so they are held to
// plainName as well.
func fileList(files []core.FileRef) (string, bool) {
	out := make([]string, len(files))
	for i, f := range files {
		if !shownExactly(f.Name) || !plainName(f.Name) {
			return "", false
		}
		out[i] = fmt.Sprintf(`"%s" (%d bytes)`, f.Name, f.Size)
	}
	return strings.Join(out, ", "), true
}

// plainName reports whether a file name has only letters of any script, digits,
// spaces and usual punctuation. It has nothing that ends a sentence or starts
// a quote as our own words do: no colon, no full stop before a space, and
// nothing that looks like one of them.
func plainName(name string) bool {
	if name == "" || strings.Contains(name, ". ") {
		return false
	}
	prev := rune(0)
	for _, r := range name {
		switch {
		case unicode.In(r, unicode.Lu, unicode.Ll, unicode.Lt, unicode.Lo), unicode.IsDigit(r):
		case strings.ContainsRune(" -_.,'()[]{}+=&@#~!%$;^", r):
		// Modifier letters: only the ones that names in Japanese and Thai have.
		// Others look like a colon or a full stop.
		case strings.ContainsRune("\u30fc\u3005\u0e46", r):
		// Accents. Those that take a place of their own belong to scripts
		// without capitals; one looks like a colon.
		case unicode.Is(unicode.Mn, r), unicode.Is(unicode.Mc, r) && unicode.In(prev, unicode.Lo, unicode.M):
		default:
			return false
		}
		prev = r
	}
	return true
}

func (a approvals) linkDecide(ctx context.Context, p ipc.LinkDecideParams) (said, ipc.LinkDecideParams, error) {
	if !p.Accept {
		return said{}, p, fmt.Errorf("%w: rejecting a link needs no approval", ipc.ErrBadRequest)
	}
	l, err := a.d.Links().Get(ctx, p.Link)
	if err != nil {
		return said{}, p, err
	}
	if l.Direction != store.LinkInbound || l.State != store.LinkPending {
		return said{}, p, fmt.Errorf("link %d is not waiting for a decision: %w", l.Num, core.ErrBadTransition)
	}
	if !l.ExpiresAt.IsZero() && !a.d.Clock().Now().Before(l.ExpiresAt) {
		return said{}, p, fmt.Errorf("link %d request expired: %w", l.Num, core.ErrBadTransition)
	}
	perm := l.Proposed
	if p.Permission != "" {
		if perm, err = permission(p.Permission); err != nil {
			return said{}, p, err
		}
	}
	if !perm.Valid() || l.Proposed.Below(perm) {
		return said{}, p, daemon.ErrBadPermission
	}
	from, err := a.remote(ctx, l.Peer, l.RemoteName)
	if err != nil {
		return said{}, p, err
	}
	session, err := a.localSession(ctx, l.Session)
	if err != nil {
		return said{}, p, err
	}
	p.Permission = string(perm)
	return said{acceptText(from, l, perm, session), l.ID}, p, nil
}

func (a approvals) linkPermit(ctx context.Context, p ipc.LinkPermissionParams) (said, ipc.LinkPermissionParams, error) {
	perm, err := permission(p.Permission)
	if err != nil {
		return said{}, p, err
	}
	l, err := a.d.Links().Active(ctx, "", p.Link)
	if err != nil {
		return said{}, p, err
	}
	who, err := a.remote(ctx, l.Peer, l.RemoteName)
	if err != nil {
		return said{}, p, err
	}
	p.Permission = string(perm)
	return said{fmt.Sprintf("Let %s use link %d at %s: %s.", who, l.Num, perm, may[perm]), l.ID}, p, nil
}

func (a approvals) connectAs(ctx context.Context, p ipc.LinkConnectAsParams) (said, ipc.LinkConnectAsParams, error) {
	perm, err := permission(p.Permission)
	if err != nil {
		return said{}, p, err
	}
	machine, remote, ok := strings.Cut(strings.TrimSpace(p.Target), "/")
	if !ok || !plainTarget(remote) {
		return said{}, p, daemon.ErrBadTarget
	}
	if !core.ValidSessionName(p.Session) {
		return said{}, p, daemon.ErrBadSessionName
	}
	session, err := (localSessions{a.d}).OpenByName(ctx, p.Session)
	if err != nil {
		return said{}, p, err
	}
	id := core.MachineID(strings.ToLower(strings.TrimSpace(machine)))
	if id == core.LocalAlias || core.IsLocal(id) {
		if remote == p.Session {
			return said{}, p, daemon.ErrSelfLink
		}
		if strings.HasPrefix(remote, "new:") {
			return said{}, p, daemon.ErrLocalManaged
		}
		id = core.LocalB
		p.Target = core.LocalAlias + "/" + remote
	} else {
		peer, _, err := a.d.Peers().Resolve(ctx, machine)
		if err != nil {
			return said{}, p, err
		}
		id = peer.MachineID
		// The ID, not the alias: a rename in between cannot redirect the call.
		p.Target = string(id) + "/" + remote
	}
	to, err := a.remote(ctx, id, remote)
	if err != nil {
		return said{}, p, err
	}
	note := ""
	if p.Note != "" {
		text, err := atTheEnd(p.Note)
		if err != nil {
			return said{}, p, err
		}
		note = " Your note to it says" + upToTheEnd + text
	}
	p.Permission = string(perm)
	return said{fmt.Sprintf("Ask %s for a link to your session %q, to use it at %s. It can then send messages and files here.%s", to, p.Session, perm, note), session}, p, nil
}

func (a approvals) allowPath(_ context.Context, p ipc.AllowPathParams) (said, ipc.AllowPathParams, error) {
	if !filepath.IsAbs(p.Path) {
		return said{}, p, fmt.Errorf("%w: path must be an absolute path", ipc.ErrBadRequest)
	}
	folder, err := a.d.AllowPaths().Resolve(filepath.Clean(p.Path))
	if err != nil {
		return said{}, p, err
	}
	if !shownExactly(folder) {
		return said{}, p, approve.ErrNotExact
	}
	p.Path = folder
	return said{text: `Let every chat on this PC send files from the folder "` + folder + `"`}, p, nil
}

// atTheEnd returns text somebody else wrote as it stands at the end of a
// prompt: exactly as it is, with each line break shown as a sign. A person
// approves what they read and the text itself is what runs, so text that
// could read as something else is refused, never changed. The only thing left
// out are line breaks around it.
//
// Several texts become one, each on lines of its own.
func atTheEnd(texts ...string) (string, error) {
	var lines []string
	length := 0
	for _, s := range texts {
		// Windows ends a line with both. A lone \r is refused below.
		s = strings.Trim(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
		length += utf8.RuneCountInString(s)
		if s == "" || strings.ContainsAny(s, lineBreakSigns) {
			return "", approve.ErrNotExact
		}
		lines = append(lines, strings.Split(s, "\n")...)
	}
	if length > maxAtEnd {
		return "", approve.ErrTooLong
	}
	hidden := 0
	for _, line := range lines {
		// A space at an end of a line cannot be seen, and can matter.
		if !allVisible(line) || strings.HasPrefix(line, " ") || strings.HasSuffix(line, " ") || !marksApart(line) {
			return "", approve.ErrNotExact
		}
		hidden += strings.Count(line, emojiSign)
	}
	if hidden > 1 {
		return "", approve.ErrNotExact
	}
	// No line has two spaces in a row: they only come from empty lines.
	return strings.ReplaceAll(strings.Join(lines, " \u23ce "), "  ", " "), nil
}

const (
	// lineBreakSigns are the sign that shows a line break, and others that
	// look like it.
	lineBreakSigns = "\u23ce\u21b5\u21b2\u2b90\u2424\u2936\u21a9\u2ba0\u240d\u240a"
	emojiSign      = "\ufe0f"
)

// marksApart reports whether no two quotation marks touch, since two can look
// like one of another kind, and whether all are of the usual kinds. The
// others quote nothing in a shell but look as if. U+2019 is what phones and
// editors make of an apostrophe.
func marksApart(s string) bool {
	prev := rune(0)
	for _, r := range s {
		if isQuote(r) && (isQuote(prev) || !strings.ContainsRune("\"'`\u2019", r)) {
			return false
		}
		prev = r
	}
	return true
}

// shownExactly reports whether a file or folder name can stand in a prompt
// between double quotes as it is. The only mark it may have is a straight
// apostrophe inside a word, as in O'Brien.
func shownExactly(name string) bool {
	if !allVisible(name) {
		return false
	}
	inWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	rs := []rune(name)
	for i, r := range rs {
		if isQuote(r) && (r != '\'' || i == 0 || i == len(rs)-1 || !inWord(rs[i-1]) || !inWord(rs[i+1]) || isQuote(rs[i-1]) || isQuote(rs[i+1])) {
			return false
		}
	}
	return true
}

// isQuote reports whether r is a quotation mark of any script, or looks
// like one: primes, accents that stand alone, modifier letters, ornaments.
func isQuote(r rune) bool {
	return unicode.Is(unicode.Quotation_Mark, r) || strings.ContainsRune(quoteLookalikes, r)
}

const quoteLookalikes = "`\u00a8\u00b4\u02b9\u02ba\u02bb\u02bc\u02bd\u02be\u02bf\u02c8\u02ca\u02cb\u02d9\u02dd\u02ee\u02f4\u02f5\u02f6" +
	"\u0374\u0384\u0385\u0559\u055a\u055b\u055d\u05f3\u05f4\u07f4\u07f5" +
	"\u1426\u1cd3\u1fbd\u1fbf\u1fef\u1ffd\u1ffe\u2032\u2033\u2034\u2035\u2036\u2037\u2057\u275b\u275c\u275d\u275e\u275f\u2760\u2e2f\u3003" +
	"\ua78b\ua78c\uff40\U0001f676\U0001f677\U0001f678"

// maxMarks is how many accents a character may carry. A pile of them covers
// the lines around it.
const maxMarks = 3

// allVisible reports whether a person can see all of s, and where one part
// ends and the next begins: two spaces in a row look like one, and an accent
// on a space, or on nothing, like a quotation mark or like dirt.
func allVisible(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	prev, marks := rune(0), 0
	for _, r := range s {
		if r == ' ' && prev == ' ' || r != ' ' && !visible(r) {
			return false
		}
		// It makes a symbol an emoji. After anything else nobody sees it.
		if r == 0xFE0F && !unicode.Is(unicode.So, prev) {
			return false
		}
		if unicode.Is(unicode.M, r) {
			if marks++; marks > maxMarks || prev == ' ' || prev == 0 {
				return false
			}
		} else {
			marks = 0
		}
		prev = r
	}
	return true
}

// visible reports whether r shows as something. U+FE0F is for allVisible to
// judge; the other variation selectors, and the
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
	return unicode.IsPrint(r) && !rightToLeft(r)
}

// rightToLeft reports whether r is in a block of scripts written from right
// to left. Windows would show the words, numbers and marks around it in
// another order than they are in.
func rightToLeft(r rune) bool {
	return r >= 0x0590 && r <= 0x08FF || r >= 0xFB1D && r <= 0xFDFF || r >= 0xFE70 && r <= 0xFEFF ||
		r >= 0x10800 && r <= 0x10FFF || r >= 0x1E800 && r <= 0x1EFFF
}
