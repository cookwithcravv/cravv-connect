package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

// localDaemon is a running daemon with no relay configured: same-machine
// links must work without one.
func localDaemon(t *testing.T) *Daemon {
	t.Helper()
	opts := d2Options(t.TempDir(), nil)
	opts.Config.RelayURL = ""
	d, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	d2Run(t, d)
	return d
}

// localShare shares a session called name in its own project folder.
func localShare(t *testing.T, d *Daemon, name string, vis core.VisibilityMode) (store.SharedSession, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sh, err := d.Shared().Share(context.Background(), d2Conn.Add(1), ShareRequest{
		Agent: "claude", ProjectDir: dir, Name: name, Visibility: core.Visibility{Mode: vis},
	})
	if err != nil {
		t.Fatal(err)
	}
	return sh.Session, dir
}

// linkOf returns the session's only link.
func linkOf(t *testing.T, d *Daemon, session string) store.Link {
	t.Helper()
	ls, err := d.Links().List(context.Background(), session)
	if err != nil || len(ls) != 1 {
		t.Fatalf("links of %s: %+v, %v", session, ls, err)
	}
	return ls[0]
}

// inboxOf drains the session's inbox.
func inboxOf(t *testing.T, d *Daemon, session string) []InboxEntry {
	t.Helper()
	es, err := d.Inbox().Check(context.Background(), session, 100)
	if err != nil {
		t.Fatal(err)
	}
	return es
}

// waitEntry collects the session's inbox until match holds for an entry.
func waitEntry(t *testing.T, d *Daemon, session, what string, match func(InboxEntry) bool) InboxEntry {
	t.Helper()
	var found *InboxEntry
	d2Eventually(t, what, func() bool {
		for _, e := range inboxOf(t, d, session) {
			if found == nil && match(e) {
				e := e
				found = &e
			}
		}
		return found != nil
	})
	return *found
}

// Discovery of "local" lists this daemon's open sessions that are not
// private, without the caller's own, at once and with no relay. A session
// cannot link to itself, and managed sessions are not offered locally.
func TestLocalDiscoveryAndConnectRules(t *testing.T) {
	ctx := context.Background()
	d := localDaemon(t)
	lead, _ := localShare(t, d, "lead", core.VisibilityAllPeers)
	localShare(t, d, "trainer", core.VisibilityAllPeers)
	localShare(t, d, "secret", core.VisibilityPrivate)
	conn := d2Conn.Add(1)
	napping, err := d.Shared().Share(ctx, conn, ShareRequest{Agent: "claude", ProjectDir: t.TempDir(), Name: "napping",
		Visibility: core.Visibility{Mode: core.VisibilityAllPeers}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Shared().Detach(ctx, napping.Session.ID, conn); err != nil { // its chat went away
		t.Fatal(err)
	}

	peer, listed, err := d.Discovery().ListFor(ctx, lead.ID, "local")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range listed.Sessions {
		names = append(names, s.Name)
	}
	if peer.MachineID != core.LocalB || peer.Alias != core.LocalAlias || !slices.Equal(names, []string{"trainer"}) {
		t.Fatalf("local lists %v for lead (peer %+v)", names, peer)
	}
	if _, listed, _ := d.Discovery().ListFor(ctx, "", "LOCAL"); len(listed.Sessions) != 2 {
		t.Fatalf("the human sees %+v", listed.Sessions)
	}
	// The local peer IDs typed as machine names mean "local", filters included.
	for _, name := range []string{string(core.LocalA), "Local.B"} {
		p, l, err := d.Discovery().ListFor(ctx, lead.ID, name)
		if err != nil || p.MachineID != core.LocalB || len(l.Sessions) != 1 || l.Sessions[0].Name != "trainer" {
			t.Fatalf("%s lists %+v for lead (peer %+v), %v", name, l.Sessions, p, err)
		}
	}

	for _, m := range []string{"local", string(core.LocalA), "LOCAL.B"} {
		if _, err := d.Links().Connect(ctx, lead.ID, m+"/lead", core.PermMessages, ""); !errors.Is(err, ErrSelfLink) {
			t.Fatalf("connect to itself via %s: %v", m, err)
		}
		if _, err := d.Links().Connect(ctx, lead.ID, m+"/new:x", core.PermMessages, ""); !errors.Is(err, ErrLocalManaged) {
			t.Fatalf("connect to a local offer via %s: %v", m, err)
		}
	}
	if p, _, _ := d.store.CountOutbox(ctx); p != 0 {
		t.Fatalf("refused connects queued %d messages", p)
	}
	for _, target := range []string{"local/secret", "local/napping", "local/nobody"} {
		if _, err := d.Links().Connect(ctx, lead.ID, target, core.PermMessages, ""); !errors.Is(err, core.ErrNotFound) {
			t.Fatalf("connect to %s: %v", target, err)
		}
	}
	if ls, _ := d.Links().List(ctx, ""); len(ls) != 0 {
		t.Fatalf("links after refused connects: %+v", ls)
	}
}

// Two chats on one daemon link through "local": the requester's side is
// keyed by local.b, the accepting side by local.a, only the receiving
// session can accept, and chat flows both ways as remote content from
// "local". Restrict and disconnect reach the other side.
func TestLocalLinkLifecycleAndChat(t *testing.T) {
	ctx := context.Background()
	d := localDaemon(t)
	lead, _ := localShare(t, d, "lead", core.VisibilityPrivate)
	trainer, _ := localShare(t, d, "trainer", core.VisibilityAllPeers)

	out, err := d.Links().Connect(ctx, lead.ID, "local/trainer", core.PermTasksAsk, "LOCAL-NOTE please")
	if err != nil {
		t.Fatal(err)
	}
	if out.Peer != core.LocalB || out.Direction != store.LinkOutbound || out.State != store.LinkPending {
		t.Fatalf("outgoing link %+v", out)
	}
	req := waitEntry(t, d, trainer.ID, "link request at trainer", func(e InboxEntry) bool { return e.Item.Kind == core.KindLinkRequest })
	if req.Alias != core.LocalAlias || !strings.Contains(req.Wrapped, `from="local"`) || !strings.Contains(req.Wrapped, "LOCAL-NOTE please") {
		t.Fatalf("request notice %+v", req)
	}
	in := linkOf(t, d, trainer.ID)
	if in.Peer != core.LocalA || in.ID != out.ID || in.Direction != store.LinkInbound || in.RemoteName != "lead" || in.RemoteSession != lead.ID {
		t.Fatalf("incoming link %+v", in)
	}
	// The requesting chat cannot accept its own request on trainer's behalf.
	if _, err := d.Links().DecideFor(ctx, lead.ID, in.Num, true, "", AuthChat); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("lead accepted trainer's request: %v", err)
	}
	if _, err := d.Links().DecideFor(ctx, trainer.ID, in.Num, true, "", AuthChat); err != nil {
		t.Fatal(err)
	}
	d2Eventually(t, "lead's link active", func() bool {
		l := linkOf(t, d, lead.ID)
		return l.State == store.LinkActive && l.PermissionOut == core.PermTasksAsk && l.RemoteName == "trainer"
	})

	// Chat both ways.
	if _, err := d.Outbound().SendEnvelope(ctx, out.Peer, core.KindChat, out.ID, core.ChatBody{Text: "LOCAL-CHAT to trainer"}); err != nil {
		t.Fatal(err)
	}
	got := waitEntry(t, d, trainer.ID, "chat at trainer", func(e InboxEntry) bool { return e.Item.Kind == core.KindChat })
	if got.Alias != core.LocalAlias || got.Session != "lead" || got.Link != in.Num || got.Permission != string(core.PermTasksAsk) ||
		!strings.Contains(got.Wrapped, "<remote_message") || !strings.Contains(got.Wrapped, "LOCAL-CHAT to trainer") {
		t.Fatalf("chat at trainer %+v", got)
	}
	if _, err := d.Outbound().SendEnvelope(ctx, in.Peer, core.KindChat, in.ID, core.ChatBody{Text: "LOCAL-CHAT to lead"}); err != nil {
		t.Fatal(err)
	}
	back := waitEntry(t, d, lead.ID, "chat at lead", func(e InboxEntry) bool { return e.Item.Kind == core.KindChat })
	if back.Session != "trainer" || back.Link != out.Num || !strings.Contains(back.Wrapped, "LOCAL-CHAT to lead") {
		t.Fatalf("chat at lead %+v", back)
	}

	// Restrict on trainer's side reaches lead.
	if _, err := d.Links().SetPermission(ctx, trainer.ID, in.Num, core.PermMessages, AuthNone); err != nil {
		t.Fatal(err)
	}
	d2Eventually(t, "lead sees messages only", func() bool { return linkOf(t, d, lead.ID).PermissionOut == core.PermMessages })
	if _, err := d.Tasks().Create(ctx, lead.ID, "", out.Num, "do it", nil); !errors.Is(err, core.ErrNotPermitted) {
		t.Fatalf("task on a messages link: %v", err)
	}

	// Disconnect from lead closes trainer's side.
	if err := d.Links().Disconnect(ctx, lead.ID, out.Num); err != nil {
		t.Fatal(err)
	}
	d2Eventually(t, "trainer's side closed", func() bool { return linkOf(t, d, trainer.ID).State == store.LinkClosed })
	if _, err := d.Links().Active(ctx, trainer.ID, in.Num); !errors.Is(err, core.ErrLinkClosed) {
		t.Fatalf("send on the closed link: %v", err)
	}
	// Nothing reaches a closed link: the gate on the receiving end drops it.
	if _, err := d.Outbound().SendEnvelope(ctx, in.Peer, core.KindChat, in.ID, core.ChatBody{Text: "LOCAL-LATE"}); err != nil {
		t.Fatal(err)
	}
	d2Eventually(t, "outbox drained", func() bool { p, _, _ := d.store.CountOutbox(ctx); return p == 0 })
	for _, e := range inboxOf(t, d, lead.ID) {
		if strings.Contains(e.Wrapped, "LOCAL-LATE") {
			t.Fatalf("chat on a closed link delivered: %+v", e)
		}
	}
}

// A local peer ID typed as the machine connects exactly like "local": the
// requester's side is keyed by local.b, the accepting side by local.a.
func TestLocalPeerIDTargetIsLocal(t *testing.T) {
	ctx := context.Background()
	d := localDaemon(t)
	lead, _ := localShare(t, d, "lead", core.VisibilityPrivate)
	trainer, _ := localShare(t, d, "trainer", core.VisibilityAllPeers)
	out, err := d.Links().Connect(ctx, lead.ID, string(core.LocalA)+"/trainer", core.PermMessages, "")
	if err != nil {
		t.Fatal(err)
	}
	if out.Peer != core.LocalB {
		t.Fatalf("requester's side keyed by %s", out.Peer)
	}
	d2Eventually(t, "request at trainer", func() bool {
		ls, _ := d.Links().List(ctx, trainer.ID)
		return len(ls) == 1 && ls[0].Peer == core.LocalA
	})
}

// Both ends of a same-machine link share its ID: the link.request the
// requester remembers is keyed by peer too, so closing the accepting end
// cannot forget the requesting end's.
func TestLinkRequestsRememberedPerPeer(t *testing.T) {
	ctx := context.Background()
	s := NewLinkService(LinkDeps{Sender: &recordingSender{}, Clock: core.NewFakeClock(testEpoch)})
	out := store.Link{Peer: core.LocalB, ID: core.NewID()}
	if err := s.sendRequest(ctx, out, core.LinkRequestBody{LinkID: out.ID}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.takeRequest(store.Link{Peer: core.LocalA, ID: out.ID}); ok {
		t.Fatal("the accepting end took the requester's link.request")
	}
	if _, ok := s.takeRequest(out); !ok {
		t.Fatal("the requester's link.request was forgotten")
	}
}

// Keying tasks by peer changes nothing between machines: a task.create
// from one machine that reuses another machine's task ID is still ignored.
func TestTaskIDOfAnotherMachineStillIgnored(t *testing.T) {
	ctx := context.Background()
	d := localDaemon(t)
	gpu, mac := newTestPeer(t, "gpu-box"), newTestPeer(t, "mac")
	mustPut(t, d.store, gpu.rec)
	mustPut(t, d.store, mac.rec)
	sess := d2Share(t, d.Shared(), "lead")
	lg := d2Link(t, d.store, gpu.rec, sess, "trainer", core.PermTasksAuto, core.PermMessages)
	lm := d2Link(t, d.store, mac.rec, sess, "other", core.PermTasksAuto, core.PermMessages)
	id := core.NewID()
	for _, c := range []struct {
		p store.Peer
		l store.Link
	}{{gpu.rec, lg}, {mac.rec, lm}} {
		env := d2Env(t, c.p, core.KindTaskCreate, c.l.ID, core.TaskCreateBody{TaskID: id, Instructions: "from " + c.p.Alias})
		if err := d.Tasks().HandleCreate(withLink(ctx, c.l), c.p, env); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := d.store.ListTasks(ctx, store.TaskFilter{ID: id})
	if err != nil || len(rows) != 1 || rows[0].Peer != gpu.rec.MachineID {
		t.Fatalf("rows %+v, %v", rows, err)
	}
}

// The same holds for files: an offer reusing another machine's file ID is
// ignored (found by ID, with no scan of every record).
func TestFileIDOfAnotherMachineStillIgnored(t *testing.T) {
	ctx := context.Background()
	d := localDaemon(t)
	gpu, mac := newTestPeer(t, "gpu-box"), newTestPeer(t, "mac")
	mustPut(t, d.store, gpu.rec)
	mustPut(t, d.store, mac.rec)
	sess := d2Share(t, d.Shared(), "lead")
	lg := d2Link(t, d.store, gpu.rec, sess, "trainer", core.PermMessages, core.PermMessages)
	lm := d2Link(t, d.store, mac.rec, sess, "other", core.PermMessages, core.PermMessages)
	id := core.NewID()
	for _, c := range []struct {
		p store.Peer
		l store.Link
	}{{gpu.rec, lg}, {mac.rec, lm}} {
		body := core.FileOfferBody{FileID: id, BlobID: "blob1", Name: "a.txt", Size: 3, Chunks: 1,
			SHA256: make([]byte, 32), Key: make([]byte, 32)}
		env := d2Env(t, c.p, core.KindFileOffer, c.l.ID, body)
		if err := d.Files().HandleOffer(withLink(ctx, c.l), c.p, env); err != nil {
			t.Fatal(err)
		}
	}
	recs, err := d.store.FilesByID(ctx, id)
	if err != nil || len(recs) != 1 || recs[0].Peer != gpu.rec.MachineID {
		t.Fatalf("records %+v, %v", recs, err)
	}
}

// localPair links lead (requester) and trainer at perm and returns both sides.
func localPair(t *testing.T, d *Daemon, perm core.Permission) (lead, trainer store.SharedSession, leadDir, trainerDir string, out, in store.Link) {
	t.Helper()
	ctx := context.Background()
	lead, leadDir = localShare(t, d, "lead", core.VisibilityAllPeers)
	trainer, trainerDir = localShare(t, d, "trainer", core.VisibilityAllPeers)
	out, err := d.Links().Connect(ctx, lead.ID, "local/trainer", perm, "")
	if err != nil {
		t.Fatal(err)
	}
	d2Eventually(t, "request at trainer", func() bool {
		ls, _ := d.Links().List(ctx, trainer.ID)
		return len(ls) == 1
	})
	in = linkOf(t, d, trainer.ID)
	auth := AuthChat
	if perm == core.PermTasksAuto {
		auth = AuthPassword
	}
	if _, err := d.Links().DecideFor(ctx, trainer.ID, in.Num, true, perm, auth); err != nil {
		t.Fatal(err)
	}
	d2Eventually(t, "lead's link active", func() bool { return linkOf(t, d, lead.ID).State == store.LinkActive })
	return lead, trainer, leadDir, trainerDir, linkOf(t, d, lead.ID), linkOf(t, d, trainer.ID)
}

// A task on a tasks-ask local link waits for the human on the receiving
// side (only there), then runs to done; both ends keep their own row under
// the same task ID, and each session sees its own.
func TestLocalTaskNeedsApproval(t *testing.T) {
	ctx := context.Background()
	d := localDaemon(t)
	lead, trainer, _, _, out, _ := localPair(t, d, core.PermTasksAsk)
	taskID, err := d.Tasks().Create(ctx, lead.ID, "", out.Num, "LOCAL-TASK sort it", nil)
	if err != nil {
		t.Fatal(err)
	}
	waitEntry(t, d, trainer.ID, "approval notice", func(e InboxEntry) bool { return e.Item.Kind == KindApprovalNotice })
	if _, err := d.Tasks().Get(ctx, trainer.ID, taskID); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("held task visible before approval: %v", err)
	}
	if tk, err := d.Tasks().Get(ctx, lead.ID, taskID); err != nil || tk.Direction != store.TaskOutbound {
		t.Fatalf("sender's view %+v, %v", tk, err)
	}
	apps, err := d.Tasks().Approvals(ctx)
	if err != nil || len(apps) != 1 || apps[0].Task.ID != taskID || apps[0].Alias != core.LocalAlias {
		t.Fatalf("approvals %+v, %v", apps, err)
	}
	if err := d.Tasks().Decide(ctx, taskID, true, AuthNone); !errors.Is(err, core.ErrAuthRequired) {
		t.Fatalf("approve without authority: %v", err)
	}
	if _, err := d.Tasks().Claim(ctx, lead.ID, taskID); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("the sender claimed its own task: %v", err)
	}
	if err := d.Tasks().Decide(ctx, taskID, true, AuthChat); err != nil {
		t.Fatal(err)
	}
	waitEntry(t, d, trainer.ID, "task delivered", func(e InboxEntry) bool { return e.Item.Kind == core.KindTaskCreate && e.Item.TaskID == taskID })
	if _, err := d.Tasks().Claim(ctx, trainer.ID, taskID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Tasks().Complete(ctx, trainer.ID, "", taskID, "LOCAL-RESULT sorted", nil); err != nil {
		t.Fatal(err)
	}
	d2Eventually(t, "sender sees done", func() bool {
		tk, err := d.Tasks().Get(ctx, lead.ID, taskID)
		return err == nil && tk.State == core.TaskDone && tk.Result == "LOCAL-RESULT sorted" && tk.ClaimedBy == "trainer"
	})
	rows, _ := d.store.ListTasks(ctx, store.TaskFilter{ID: taskID})
	if len(rows) != 2 {
		t.Fatalf("rows %+v", rows)
	}
	for _, r := range rows {
		if r.Direction == store.TaskOutbound && r.Peer != core.LocalB || r.Direction == store.TaskInbound && r.Peer != core.LocalA {
			t.Fatalf("row keyed by the wrong peer: %+v", r)
		}
	}
}

// On a tasks-auto link a task is queued at once, in either direction once
// the other side raises its permission too, and files travel through the
// local blob store into files/local/.
func TestLocalTasksAutoAndFiles(t *testing.T) {
	ctx := context.Background()
	d := localDaemon(t)
	lead, trainer, leadDir, trainerDir, out, in := localPair(t, d, core.PermTasksAuto)
	taskID, err := d.Tasks().Create(ctx, lead.ID, leadDir, out.Num, "LOCAL-AUTO", nil)
	if err != nil {
		t.Fatal(err)
	}
	waitEntry(t, d, trainer.ID, "task queued", func(e InboxEntry) bool { return e.Item.Kind == core.KindTaskCreate && e.Item.TaskID == taskID })
	if _, err := d.Tasks().Claim(ctx, trainer.ID, taskID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Tasks().Fail(ctx, trainer.ID, taskID, "LOCAL-FAIL nope"); err != nil {
		t.Fatal(err)
	}
	d2Eventually(t, "sender sees failed", func() bool {
		tk, err := d.Tasks().Get(ctx, lead.ID, taskID)
		return err == nil && tk.State == core.TaskFailed
	})

	// The other direction: lead lets trainer send tasks too.
	if _, err := d.Links().SetPermission(ctx, lead.ID, out.Num, core.PermTasksAuto, AuthPassword); err != nil {
		t.Fatal(err)
	}
	d2Eventually(t, "trainer may send tasks", func() bool { return linkOf(t, d, trainer.ID).PermissionOut == core.PermTasksAuto })
	back, err := d.Tasks().Create(ctx, trainer.ID, trainerDir, in.Num, "LOCAL-BACK", nil)
	if err != nil {
		t.Fatal(err)
	}
	waitEntry(t, d, lead.ID, "task at lead", func(e InboxEntry) bool { return e.Item.Kind == core.KindTaskCreate && e.Item.TaskID == back })
	if _, err := d.Tasks().Claim(ctx, lead.ID, back); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(leadDir, "result.txt"), []byte("LOCAL-FILE result\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Tasks().Complete(ctx, lead.ID, leadDir, back, "done", []string{"result.txt"}); err != nil {
		t.Fatal(err)
	}
	d2Eventually(t, "trainer sees done with the file", func() bool {
		tk, err := d.Tasks().Get(ctx, trainer.ID, back)
		return err == nil && tk.State == core.TaskDone && len(tk.ResultFiles) == 1
	})

	// A file on its own.
	if err := os.WriteFile(filepath.Join(trainerDir, "data.csv"), []byte("a,b\n1,2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref, err := d.Files().SendFile(ctx, in, trainerDir, "data.csv", "")
	if err != nil {
		t.Fatal(err)
	}
	note := waitEntry(t, d, lead.ID, "file at lead", func(e InboxEntry) bool { return e.FileID == ref.FileID && e.Path != "" })
	if want := filepath.Join(d.opts.Paths.Files, core.LocalAlias) + string(filepath.Separator); !strings.HasPrefix(note.Path, want) {
		t.Fatalf("saved to %s, want under %s", note.Path, want)
	}
	if b, err := os.ReadFile(note.Path); err != nil || string(b) != "a,b\n1,2\n" {
		t.Fatalf("received %q, %v", b, err)
	}
	recs, _ := d.Files().List(ctx)
	var sent, got int
	for _, r := range recs {
		if r.FileID != ref.FileID {
			continue
		}
		switch {
		case r.Direction == store.TaskOutbound && r.Peer == core.LocalA && r.State == store.FileSent:
			sent++
		case r.Direction == store.TaskInbound && r.Peer == core.LocalB && r.State == store.FileDone:
			got++
		}
	}
	if sent != 1 || got != 1 {
		t.Fatalf("file records %+v", recs)
	}
	// The receiver deleted the local blob once it had the file.
	d2Eventually(t, "local blobs cleaned up", func() bool {
		ents, _ := os.ReadDir(filepath.Join(d.opts.Paths.Home, "localblobs"))
		return len(ents) == 0
	})
}

// The kill switch closes local links on both sides and stops loopback
// delivery until resume.
func TestLocalKillSwitch(t *testing.T) {
	ctx := context.Background()
	d := localDaemon(t)
	lead, trainer, _, _, out, _ := localPair(t, d, core.PermMessages)
	if err := d.Kill().Kill(ctx); err != nil {
		t.Fatal(err)
	}
	for _, s := range []store.SharedSession{lead, trainer} {
		if l := linkOf(t, d, s.ID); l.State != store.LinkClosed || l.Reason != core.CloseKilled {
			t.Fatalf("%s's link after kill %+v", s.Name, l)
		}
	}
	// Queued while killed (the IPC gate refuses agent sends): nothing is delivered.
	if _, err := d.Outbound().SendEnvelope(ctx, out.Peer, core.KindChat, out.ID, core.ChatBody{Text: "LOCAL-KILLED"}); err != nil {
		t.Fatal(err)
	}
	if err := d.Outbound().SendDue(ctx); err != nil {
		t.Fatal(err)
	}
	if p, _, _ := d.store.CountOutbox(ctx); p == 0 {
		t.Fatal("delivered while killed")
	}
	if err := d.Kill().Resume(ctx, true); err != nil {
		t.Fatal(err)
	}
	d2Eventually(t, "outbox drained after resume", func() bool { p, _, _ := d.store.CountOutbox(ctx); return p == 0 })
	for _, e := range inboxOf(t, d, trainer.ID) {
		if strings.Contains(e.Wrapped, "LOCAL-KILLED") {
			t.Fatal("chat on a link the kill switch closed was delivered")
		}
	}
}
