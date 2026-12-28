package e2e

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/ipc"
)

// TestAcceptance_5_OneApproval pins criterion 5, "One approval": "A link
// request is decided once, on the accepting side.", "A task under an "ask
// each time" link is decided once, on the receiving side." and "The
// sender always sees a task's state, including `seen`, so "stuck" and
// "slow" look different."
//
// The accepting chat's client shows forms (elicitation) for the link;
// for the task its human dismisses the form, as the VS Code extension
// does, and decides with the confirmation code from the desktop.
func TestAcceptance_5_OneApproval(t *testing.T) {
	t.Parallel()
	_, mac, gpu := NewPair(t)
	human := &Human{}
	trainer, _ := newClaudeAgent(t, gpu, "chat-trainer", human)
	lead, _ := newClaudeAgent(t, mac, "chat-lead", nil)
	shareChat(t, trainer, "trainer", "all-peers")
	shareChat(t, lead, "lead", "private")

	// The link: one decision, by the accepting side's human, in a form.
	var out ipc.LinkView
	lead.decode("connect", map[string]any{"target": "bob/trainer", "permission": "tasks-ask", "note": "ACC5-NOTE"}, &out)
	gpu.WaitLink(wait, "the request", func(l ipc.LinkView) bool { return l.State == "pending" && l.Direction == "in" })
	if text := lead.call("review_pending", nil); text != "Nothing is waiting for a decision." {
		t.Fatalf("the requester was asked: %q", text)
	}
	human.Answer(Choose("accept"))
	trainer.call("review_pending", nil)
	mac.WaitLink(wait, "active on both sides", func(l ipc.LinkView) bool { return l.Link == out.Link && l.State == "active" })
	if n := len(human.Forms()); n != 1 {
		t.Fatalf("the accepting human saw %d forms, want 1", n)
	}
	if title, _ := mac.Desktop.Last(); title != "" {
		t.Fatalf("the requesting machine notified its human: %q", title)
	}
	trainer.call("check_inbox", nil)
	lead.call("check_inbox", nil)

	// The task: held for the receiving human, who decides once.
	var task ipc.TaskCreateResult
	lead.decode("create_task", map[string]any{"link": out.Link, "instructions": "ACC5-TASK train for one epoch"}, &task)
	state := func() string {
		var tv ipc.TaskView
		if err := json.Unmarshal([]byte(lead.call("get_task", map[string]any{"task_id": task.TaskID})), &tv); err != nil {
			t.Fatal(err)
		}
		return tv.State
	}
	Eventually(t, wait, "the sender sees awaiting_approval", func() bool { return state() == "awaiting_approval" })
	human.Answer(Dismiss("decline"))
	text := trainer.call("review_pending", nil)
	code := gpu.Desktop.Code()
	item := "task-" + task.TaskID
	if len(code) != 4 || !strings.Contains(text, item) || strings.Contains(text, code) {
		t.Fatalf("review_pending %q with code %q", text, code)
	}
	if text := trainer.call("review_pending", map[string]any{"item": item, "decision": "accept", "code": code}); !strings.Contains(text, "approved by the human") {
		t.Fatalf("the typed code %q", text)
	}
	// Approved, but its session has not read it yet: queued, not seen.
	Eventually(t, wait, "the sender sees queued", func() bool { return state() == "queued" })
	if text := trainer.call("check_inbox", nil); !strings.Contains(text, "ACC5-TASK") {
		t.Fatalf("check_inbox %q", text)
	}
	Eventually(t, wait, "the sender sees seen", func() bool { return state() == "seen" })

	// Nothing asks again: not the chat, not the human's terminal.
	if text := trainer.call("review_pending", nil); text != "Nothing is waiting for a decision." {
		t.Fatalf("asked again: %q", text)
	}
	var held ipc.ApprovalsListResult
	Call(t, gpu.Unlocked(), ipc.MethodApprovalsList, nil, &held)
	if len(held.Tasks) != 0 {
		t.Fatalf("the terminal still holds %+v", held.Tasks)
	}
	if n := len(human.Forms()); n != 2 {
		t.Fatalf("the human saw %d forms, want 2 (the link, the task)", n)
	}

	// The worker runs it; the sender sees every step.
	for _, step := range []struct{ tool, state string }{{"claim_task", "claimed"}, {"update_task", "running"}, {"complete_task", "done"}} {
		args := map[string]any{"task_id": task.TaskID}
		switch step.tool {
		case "update_task":
			args["note"] = "halfway"
		case "complete_task":
			args["result"] = "ACC5-RESULT"
		}
		trainer.call(step.tool, args)
		Eventually(t, wait, fmt.Sprintf("the sender sees %s", step.state), func() bool { return state() == step.state })
	}
}
