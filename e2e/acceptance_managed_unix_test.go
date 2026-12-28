//go:build unix

package e2e

import (
	"strings"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

// TestAcceptance_4_ExistingOrNew pins criterion 4, "Existing or new": "A
// host can link to a session the remote side already has open." and "A
// host can also ask the remote daemon to start a managed session in a
// folder the remote owner pre-approved. This works with no human at the
// remote machine."
//
// The GPU box's agent is the fake claude (this test binary), so the runs
// are real processes without calling Claude. Not parallel: it sets the
// fake agent's environment.
func TestAcceptance_4_ExistingOrNew(t *testing.T) {
	p := newManagedPair(t, "reply", ipc.OfferSetParams{Label: "trainer", Permission: "tasks-auto", RunMode: "edit-in-folder"})
	lead, _ := newClaudeAgent(t, p.mac, "chat-lead", nil)
	shareChat(t, lead, "lead", "private")

	// Existing: a chat the GPU box's human has open.
	wakeword := p.gpu.Share("claude", "wakeword", "all-peers")
	var listed ipc.SessionsListResult
	lead.decode("sessions", map[string]any{"machine": "gpu-box"}, &listed)
	if len(listed.Sessions) != 1 || listed.Sessions[0].Name != "wakeword" || listed.Sessions[0].Kind != "live" {
		t.Fatalf("the Mac sees sessions %+v", listed.Sessions)
	}
	if len(listed.Offers) != 1 || listed.Offers[0].Label != "trainer" || listed.Offers[0].MaxPermission != "tasks-auto" {
		t.Fatalf("the Mac sees offers %+v", listed.Offers)
	}
	var existing ipc.LinkView
	lead.decode("connect", map[string]any{"target": "gpu-box/wakeword", "permission": "messages"}, &existing)
	in := p.gpu.WaitLink(wait, "the request to wakeword", func(l ipc.LinkView) bool { return l.State == "pending" && l.Session == "wakeword" })
	p.gpu.Decide(in.Link, true, "")
	p.mac.WaitLink(wait, "linked to the open chat", func(l ipc.LinkView) bool { return l.Link == existing.Link && l.State == "active" })
	lead.call("send_message", map[string]any{"link": existing.Link, "text": "ACC4-EXISTING"})
	WaitItem(t, wakeword.C, wait, "the open chat gets it", func(it ipc.InboxView) bool { return strings.Contains(it.Wrapped, "ACC4-EXISTING") })

	// New: the offer starts a managed session and accepts the link with
	// nobody at the GPU box (no decision, no notification).
	desktopBefore, _ := p.gpu.Desktop.Last()
	var created ipc.LinkView
	lead.decode("connect", map[string]any{"target": "gpu-box/new:trainer", "permission": "tasks-auto"}, &created)
	link := p.mac.WaitLink(wait, "the managed link", func(l ipc.LinkView) bool { return l.Link == created.Link && l.State == "active" })
	if link.PermissionOut != "tasks-auto" || !strings.HasPrefix(link.RemoteSession, "trainer-") {
		t.Fatalf("managed link %+v", link)
	}
	var task ipc.TaskCreateResult
	lead.decode("create_task", map[string]any{"link": link.Link, "instructions": "ACC4-NEW count the lines"}, &task)
	Eventually(t, wait, "the managed session finished the task", func() bool {
		return strings.Contains(lead.call("get_task", map[string]any{"task_id": task.TaskID}), `"state": "done"`)
	})
	recs := p.runs(t, 1)
	if recs[0].Dir != p.folder || !strings.Contains(recs[0].Prompt, "ACC4-NEW count the lines") {
		t.Fatalf("the run %+v", recs[0])
	}
	if after, _ := p.gpu.Desktop.Last(); after != desktopBefore {
		t.Fatalf("the GPU box asked its human: %q", after)
	}

	// Only a folder the owner pre-approved: an unknown offer is not found.
	if text, isErr := lead.try("connect", map[string]any{"target": "gpu-box/new:elsewhere", "permission": "messages"}); !isErr || !strings.Contains(text, "not found") {
		t.Fatalf("connect to an unknown offer: %q", text)
	}
}
