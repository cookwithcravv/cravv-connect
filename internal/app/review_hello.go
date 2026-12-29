package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/cookwithcravv/cravv-connect/internal/approve"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/daemon"
	"github.com/cookwithcravv/cravv-connect/internal/hello"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

// Hello accepts one item if the human approves it in a Windows Hello prompt.
// The chat that asks for the prompt is the one that must not decide, so all
// it chooses is the item: the text and the level are the daemon's.
func (a review) Hello(ctx context.Context, sessionID, item string) (ipc.ReviewDecideResult, error) {
	if err := daemon.ValidReviewItem(item); err != nil {
		return ipc.ReviewDecideResult{}, err
	}
	if !a.d.Approvals().Available() {
		return ipc.ReviewDecideResult{}, hello.ErrUnavailable
	}
	return a.decide(ctx, sessionID, item, daemon.HelloDecider{
		Ask: a.d.Approvals().AskNow, Kills: a.d.Kill().Kills, Describe: approvals{a.d}.describeItem,
	})
}

// describeItem is the prompt for a decision asked for in a chat. There is no
// number to compare, since the chat's model controls what the chat shows. So
// the text says what is decided, for whom and at what level in our words, then
// what the other side wrote, in full and up to the end, or there is no prompt.
// Only the names of a task's files may be missing: when they cannot be shown
// exactly or do not fit, the text says how many there are and that they are not
// shown.
func (a approvals) describeItem(ctx context.Context, req daemon.DecisionRequest, perm core.Permission) (string, error) {
	l := req.Link
	from, err := a.remote(ctx, l.Peer, l.RemoteName)
	if err != nil {
		return "", err
	}
	id := l.Session
	if req.Task != nil {
		id = req.Task.ToSession
	}
	session, err := a.localSession(ctx, id)
	if err != nil {
		return "", err
	}
	if req.Task != nil {
		return taskText(from, l, session, *req.Task)
	}

	text := acceptText(from, l, perm, session)
	if perm != l.Proposed {
		text += fmt.Sprintf(" It asked for %s.", l.Proposed)
	}
	// Only one text can run to the end. The purpose is always one line, so
	// with both the first line break is the one between them.
	var says string
	switch {
	case l.RemotePurpose != "" && l.Note != "":
		if strings.ContainsAny(l.RemotePurpose, "\r\n") {
			return "", approve.ErrNotExact
		}
		text += " Its purpose (first line) and its note (the rest) say" + upToTheEnd
		says, err = atTheEnd(l.RemotePurpose, l.Note)
	case l.RemotePurpose != "":
		text += " Its purpose says" + upToTheEnd
		says, err = atTheEnd(l.RemotePurpose)
	case l.Note != "":
		text += " Its note says" + upToTheEnd
		says, err = atTheEnd(l.Note)
	}
	return text + says, err
}
