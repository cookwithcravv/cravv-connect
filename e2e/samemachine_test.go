package e2e

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

// newSoloNode is one machine with no relay configured: chats on it link to
// each other through "local" without any network.
func newSoloNode(t *testing.T) *Node {
	t.Helper()
	n := NewNode(t, nil, "solo", NodeOptions{})
	if st := n.Status(); st.RelayURL != "" || st.RelayConnected {
		t.Fatalf("the node has a relay: %+v", st)
	}
	return n
}

// soloLinks returns the links an MCP chat sees.
func soloLinks(t *testing.T, m *mcpAgent) []ipc.LinkView {
	t.Helper()
	var r ipc.LinksResult
	m.decode("links", nil, &r)
	return r.Links
}

// Two chats on one daemon, with no relay, through the real MCP server: both
// share, one connects to local/<other>, the other accepts in its chat, chat
// goes both ways as remote content from "local", a task on the tasks-ask
// link waits for the receiving human and then completes, a file arrives,
// and restrict and disconnect reach the other chat.
func TestSameMachineLinksEndToEnd(t *testing.T) {
	t.Parallel()
	n := newSoloNode(t)
	human := &Human{}
	trainer, _ := newClaudeAgent(t, n, "chat-trainer", human)
	lead, _ := newClaudeAgent(t, n, "chat-lead", nil)
	shareChat(t, trainer, "trainer", "all-peers")
	shareChat(t, lead, "lead", "all-peers")

	// This machine is listed first, as local; it is not a paired device.
	var machines ipc.PeerListResult
	lead.decode("machines", nil, &machines)
	if len(machines.Peers) != 1 || machines.Peers[0].Alias != "local" || !machines.Peers[0].Local {
		t.Fatalf("machines %+v", machines.Peers)
	}
	if _, ok := n.PeerView("local"); ok {
		t.Fatal("local is listed as a paired device")
	}
	var listed ipc.SessionsListResult
	lead.decode("sessions", map[string]any{"machine": "local"}, &listed)
	if listed.Machine != "local" || len(listed.Sessions) != 1 || listed.Sessions[0].Name != "trainer" ||
		!strings.Contains(listed.Sessions[0].Wrapped, `<remote_message from="local"`) {
		t.Fatalf("sessions local %+v", listed)
	}
	if text, isErr := lead.try("connect", map[string]any{"target": "local/lead", "permission": "messages"}); !isErr ||
		!strings.Contains(text, "cannot link to itself") {
		t.Fatalf("connect to itself: %v %q", isErr, text)
	}

	// The link: requested by lead, decided once, in trainer's chat.
	var out ipc.LinkView
	lead.decode("connect", map[string]any{"target": "local/trainer", "permission": "tasks-ask", "note": "SAME-NOTE please"}, &out)
	if out.Machine != "local" || out.State != "pending" || out.Direction != "out" {
		t.Fatalf("connect %+v", out)
	}
	n.WaitLink(wait, "the request", func(l ipc.LinkView) bool { return l.State == "pending" && l.Direction == "in" && l.Machine == "local" })
	if text := lead.call("review_pending", nil); text != "Nothing is waiting for a decision." {
		t.Fatalf("the requesting chat was asked: %q", text)
	}
	human.Answer(Choose("accept"))
	if text := trainer.call("review_pending", nil); !strings.Contains(text, "accepted") {
		t.Fatalf("review_pending %q", text)
	}
	Eventually(t, wait, "lead's link active", func() bool {
		ls := soloLinks(t, lead)
		return len(ls) == 1 && ls[0].State == "active" && ls[0].PermissionOut == "tasks-ask" && ls[0].RemoteSession == "trainer"
	})
	tl := soloLinks(t, trainer)
	if len(tl) != 1 || tl[0].State != "active" || tl[0].Machine != "local" || tl[0].RemoteSession != "lead" || tl[0].Link == out.Link {
		t.Fatalf("trainer's links %+v (lead's is %d)", tl, out.Link)
	}
	in := tl[0]
	trainer.call("check_inbox", nil)
	lead.call("check_inbox", nil)

	// Chat both ways, wrapped as remote content from "local".
	lead.call("send_message", map[string]any{"link": out.Link, "text": "SAME-CHAT hello trainer"})
	var inbox string
	Eventually(t, wait, "chat at trainer", func() bool {
		inbox += trainer.call("check_inbox", nil)
		return strings.Contains(inbox, "SAME-CHAT hello trainer")
	})
	if !strings.Contains(inbox, `<remote_message from="local" session="lead"`) {
		t.Fatalf("trainer's inbox %q", inbox)
	}
	trainer.call("send_message", map[string]any{"link": in.Link, "text": "SAME-CHAT hello lead"})
	var leadInbox string
	Eventually(t, wait, "chat at lead", func() bool {
		leadInbox += lead.call("check_inbox", nil)
		return strings.Contains(leadInbox, "SAME-CHAT hello lead")
	})
	if !strings.Contains(leadInbox, `<remote_message from="local" session="trainer"`) {
		t.Fatalf("lead's inbox %q", leadInbox)
	}

	// A task on the tasks-ask link: the receiving human approves it once.
	const instr = "SAME-TASK sort the dataset"
	var task ipc.TaskCreateResult
	lead.decode("create_task", map[string]any{"link": out.Link, "instructions": instr}, &task)
	state := func(m *mcpAgent) ipc.TaskView {
		var tv ipc.TaskView
		if err := json.Unmarshal([]byte(m.call("get_task", map[string]any{"task_id": task.TaskID})), &tv); err != nil {
			t.Fatal(err)
		}
		return tv
	}
	Eventually(t, wait, "the sender sees awaiting_approval", func() bool { return state(lead).State == "awaiting_approval" })
	if text, isErr := trainer.try("get_task", map[string]any{"task_id": task.TaskID}); !isErr || strings.Contains(text, instr) {
		t.Fatalf("the held task is visible before approval: %q", text)
	}
	if text := lead.call("review_pending", nil); text != "Nothing is waiting for a decision." {
		t.Fatalf("the sending chat was asked to approve: %q", text)
	}
	human.Answer(Dismiss("decline"))
	text := trainer.call("review_pending", nil)
	code := n.Desktop.Code()
	item := "task-" + task.TaskID
	if len(code) != 4 || !strings.Contains(text, item) || strings.Contains(text, code) {
		t.Fatalf("review_pending %q with code %q", text, code)
	}
	if text := trainer.call("review_pending", map[string]any{"item": item, "decision": "accept", "code": code}); !strings.Contains(text, "approved by the human") {
		t.Fatalf("the typed code %q", text)
	}
	Eventually(t, wait, "task in trainer's inbox", func() bool {
		inbox += trainer.call("check_inbox", nil)
		return strings.Contains(inbox, instr)
	})
	onlyWrapped(t, "worker get_task", trainer.call("get_task", map[string]any{"task_id": task.TaskID}), instr)
	var tv ipc.TaskView
	trainer.decode("claim_task", map[string]any{"task_id": task.TaskID}, &tv)
	if tv.State != "claimed" {
		t.Fatalf("claim_task %+v", tv)
	}
	if text, isErr := lead.try("claim_task", map[string]any{"task_id": task.TaskID}); !isErr {
		t.Fatalf("the sender claimed its own task: %q", text)
	}
	trainer.decode("update_task", map[string]any{"task_id": task.TaskID, "note": "SAME-NOTE halfway"}, &tv)
	trainer.decode("complete_task", map[string]any{"task_id": task.TaskID, "result": "SAME-RESULT sorted"}, &tv)
	Eventually(t, wait, "the sender sees the result", func() bool {
		tv := state(lead)
		return tv.State == "done" && strings.Contains(tv.Wrapped, "SAME-RESULT sorted")
	})
	onlyWrapped(t, "sender get_task", lead.call("get_task", map[string]any{"task_id": task.TaskID}), "SAME-RESULT sorted")

	// A file, through the local blob store into files/local/.
	data := []byte("SAME-FILE contents\n")
	if err := os.WriteFile(filepath.Join(n.Proj, "same.txt"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	var sent ipc.FileSendResult
	lead.decode("send_file", map[string]any{"link": out.Link, "path": "same.txt"}, &sent)
	Eventually(t, wait, "file notice in trainer's inbox", func() bool {
		inbox += trainer.call("check_inbox", nil)
		return strings.Contains(inbox, "same.txt") && strings.Contains(inbox, "saved to")
	})
	dir := filepath.Join(n.Paths.Files, "local")
	ents, err := os.ReadDir(dir)
	if err != nil || len(ents) != 1 {
		t.Fatalf("files/local: %v, %v", ents, err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, ents[0].Name())); err != nil || string(got) != string(data) {
		t.Fatalf("received %q, %v", got, err)
	}

	// restrict lowers what lead may do; raising needs the password.
	if text := trainer.call("restrict", map[string]any{"link": in.Link, "permission": "messages"}); !strings.Contains(text, "now allows messages") {
		t.Fatalf("restrict: %q", text)
	}
	if text, isErr := trainer.try("restrict", map[string]any{"link": in.Link, "permission": "tasks-ask"}); !isErr || !strings.Contains(text, "password") {
		t.Fatalf("raise: %v %q", isErr, text)
	}
	Eventually(t, wait, "lead sees messages only", func() bool {
		ls := soloLinks(t, lead)
		return len(ls) == 1 && ls[0].PermissionOut == "messages"
	})
	if text, isErr := lead.try("create_task", map[string]any{"link": out.Link, "instructions": "SAME-TASK again"}); !isErr {
		t.Fatalf("task on a messages link: %q", text)
	}

	// disconnect closes both sides.
	lead.call("disconnect", map[string]any{"link": out.Link})
	n.WaitLink(wait, "trainer's side closed", func(l ipc.LinkView) bool { return l.Link == in.Link && l.State == "closed" })
	if msg, isErr := trainer.try("send_message", map[string]any{"link": in.Link, "text": "x"}); !isErr {
		t.Fatalf("send on a closed link: %s", msg)
	}
}

// The kill switch closes same-machine links on both sides and stops
// loopback delivery: nothing is sent while it is on, and nothing reaches
// either chat after resume.
func TestSameMachineKillSwitch(t *testing.T) {
	t.Parallel()
	n := newSoloNode(t)
	human := &Human{}
	trainer, _ := newClaudeAgent(t, n, "chat-trainer", human)
	lead, _ := newClaudeAgent(t, n, "chat-lead", nil)
	shareChat(t, trainer, "trainer", "all-peers")
	shareChat(t, lead, "lead", "private")
	var out ipc.LinkView
	lead.decode("connect", map[string]any{"target": "local/trainer", "permission": "messages"}, &out)
	n.WaitLink(wait, "the request", func(l ipc.LinkView) bool { return l.State == "pending" && l.Direction == "in" })
	human.Answer(Choose("accept"))
	trainer.call("review_pending", nil)
	Eventually(t, wait, "active", func() bool {
		ls := soloLinks(t, lead)
		return len(ls) == 1 && ls[0].State == "active"
	})
	in := soloLinks(t, trainer)[0]

	lead.call("kill_switch", nil)
	// The API refuses links while killed: read the daemon's records.
	ls, err := n.Daemon.Links().List(context.Background(), "")
	if err != nil || len(ls) != 2 {
		t.Fatalf("links %+v, %v", ls, err)
	}
	for _, l := range ls {
		if l.State != "closed" || l.Reason != "killed" {
			t.Fatalf("link after the kill switch %+v", l)
		}
	}
	if text, isErr := trainer.try("send_message", map[string]any{"link": in.Link, "text": "SAME-KILLED"}); !isErr {
		t.Fatalf("sent while killed: %q", text)
	}
	if st := n.Status(); !st.Killed {
		t.Fatalf("status %+v", st)
	}
	Call(t, n.Unlocked(), ipc.MethodResume, nil, nil)
	Eventually(t, wait, "the outbox drains", func() bool { return n.Status().OutboxPending == 0 })
	for _, m := range []*mcpAgent{lead, trainer} {
		if text := m.call("check_inbox", nil); strings.Contains(text, "SAME-KILLED") {
			t.Fatalf("delivered after the kill switch: %q", text)
		}
	}
	for _, l := range n.AllLinks() {
		if l.State != "closed" {
			t.Fatalf("a link reopened after resume %+v", l)
		}
	}
}
