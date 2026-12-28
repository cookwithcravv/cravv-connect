package app

import (
	"context"
	"fmt"
	"unicode/utf8"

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
// the text says everything about the item, or there is no prompt: what is
// decided, by whom and at what level in our words, then what the other side
// wrote, in quotes.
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
		return taskText(req, session, from)
	}

	text := fmt.Sprintf("Accept link %d from %s to your session %q at %s: %s.", l.Num, from, session, perm, may[perm])
	if perm != l.Proposed {
		text += fmt.Sprintf(" It asked for %s.", l.Proposed)
	}
	quoted := 0
	for _, part := range []struct{ label, text string }{{"Its purpose says", l.RemotePurpose}, {"Its note says", l.Note}} {
		if part.text == "" {
			continue
		}
		q, err := quoteText(part.text)
		if err != nil {
			return "", err
		}
		if quoted += utf8.RuneCountInString(q) - 2; quoted > maxQuoted {
			return "", approve.ErrTooLong
		}
		text += " " + part.label + ": " + q
	}
	return text, nil
}

func taskText(req daemon.DecisionRequest, session, from string) (string, error) {
	says, err := quoteText(req.Task.Instructions)
	if err != nil {
		return "", err
	}
	action := fmt.Sprintf("Let your session %q carry out a task from %s on link %d at %s.", session, from, req.Link.Num, req.Link.PermissionIn)
	says = " The task says: " + says
	files := req.Task.Files
	if len(files) == 0 {
		return action + says, nil
	}
	action += fmt.Sprintf(" Files that come with it: %d", len(files))
	if list, ok := fileList(files); ok {
		if full := action + "." + says + ". Its files: " + list; utf8.RuneCountInString(full) <= approve.MaxPrompt {
			return full, nil
		}
	}
	return action + ", not shown here." + says, nil
}
