package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/config"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/ipc"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

const gpuID core.MachineID = "gpumachineid00000000"

type harness struct {
	w     *world
	clock *core.FakeClock
	sock  string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir, err := os.MkdirTemp("", "api")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	h := &harness{w: newWorld(), clock: core.NewFakeClock(time.Unix(1_700_000_000, 0)), sock: config.SocketPath(dir)}
	h.w.peers["gpu-box"] = store.Peer{MachineID: gpuID, Alias: "gpu-box"}
	srv := NewServer(h.w.ports(), h.clock, nil)
	ln, err := ipc.Listen(h.sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { srv.Serve(ctx, ln); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return h
}

func (h *harness) dial(t *testing.T) *ipc.Client {
	t.Helper()
	c, err := ipc.Dial(h.sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func (h *harness) session(t *testing.T) *ipc.Client {
	t.Helper()
	c := h.dial(t)
	var r ipc.SessionRegisterResult
	if err := c.Call(context.Background(), ipc.MethodSessionRegister, ipc.SessionRegisterParams{Agent: "claude", ProjectDir: abs("/work/proj"), PID: 42}, &r); err != nil {
		t.Fatal(err)
	}
	if r.Name != "claude@proj" {
		t.Fatalf("name %q", r.Name)
	}
	return c
}

// shared opens a registered connection that shared the session "lead"
// (the fake binds it as S<n>).
func (h *harness) shared(t *testing.T) *ipc.Client {
	t.Helper()
	c := h.session(t)
	if err := c.Call(context.Background(), ipc.MethodSessionShare, ipc.SessionShareParams{Name: "lead"}, nil); err != nil {
		t.Fatal(err)
	}
	return c
}

func unlock(t *testing.T, c *ipc.Client) {
	t.Helper()
	if err := c.Call(context.Background(), ipc.MethodAuthUnlock, ipc.UnlockParams{Password: "hunter2"}, nil); err != nil {
		t.Fatal(err)
	}
}

var bg = context.Background()

func TestEveryMethodRegisteredWithGate(t *testing.T) {
	w := newWorld()
	srv := NewServer(w.ports(), core.SystemClock{}, nil)
	want := map[string]ipc.Gate{
		ipc.MethodSessionRegister: ipc.GateNone,
		ipc.MethodStatus:          ipc.GateAllowWhenKilled,
		ipc.MethodChatSend:        ipc.GateShared,
		ipc.MethodInboxCheck:      ipc.GateShared,
		ipc.MethodInboxWait:       ipc.GateShared,
		ipc.MethodTaskCreate:      ipc.GateShared,
		ipc.MethodTaskGet:         ipc.GateShared,
		ipc.MethodTaskClaim:       ipc.GateShared,
		ipc.MethodTaskUpdate:      ipc.GateShared,
		ipc.MethodTaskComplete:    ipc.GateShared,
		ipc.MethodTaskFail:        ipc.GateShared,
		ipc.MethodTaskCancel:      ipc.GateShared,
		ipc.MethodFileSend:        ipc.GateShared,
		ipc.MethodPeerList:        ipc.GateAllowWhenKilled,
		ipc.MethodPeerPause:       ipc.GateNone,
		ipc.MethodPeerResume:      ipc.GateNone,
		ipc.MethodPeerUnpair:      ipc.GateNone,
		ipc.MethodPeerAlias:       ipc.GateNone,
		ipc.MethodKill:            ipc.GateAllowWhenKilled,
		ipc.MethodResume:          ipc.GateUnlock | ipc.GateAllowWhenKilled,
		ipc.MethodAuthUnlock:      ipc.GateAllowWhenKilled,
		ipc.MethodPairStart:       ipc.GateUnlock,
		ipc.MethodPairAwait:       ipc.GateUnlock,
		ipc.MethodJoinStart:       ipc.GateUnlock,
		ipc.MethodPairFinalize:    ipc.GateUnlock,
		ipc.MethodApprovalsList:   ipc.GateUnlock,
		ipc.MethodApprovalStart:   ipc.GateAllowWhenKilled,
		ipc.MethodApprovalWait:    ipc.GateAllowWhenKilled,
		ipc.MethodApprovalCancel:  ipc.GateAllowWhenKilled,
		ipc.MethodApprovalsDecide: ipc.GateUnlock,
		ipc.MethodFilesList:       ipc.GateNone,
		ipc.MethodAllowPathAdd:    ipc.GateUnlock,
		ipc.MethodResetIdentity:   ipc.GateUnlock | ipc.GateAllowWhenKilled,
		ipc.MethodAuditRead:       ipc.GateAllowWhenKilled,
		ipc.MethodHookCounts:      ipc.GateAllowWhenKilled,
		ipc.MethodDaemonShutdown:  ipc.GateAllowWhenKilled,
		ipc.MethodSessionShare:    ipc.GateSession,
		ipc.MethodSessionClose:    ipc.GateShared,
		ipc.MethodSessionSet:      ipc.GateShared,
		ipc.MethodSessionReattach: ipc.GateSession,
		ipc.MethodSessionListen:   ipc.GateNone,
		ipc.MethodMachines:        ipc.GateAllowWhenKilled,
		ipc.MethodSessionsList:    ipc.GateNone,
		ipc.MethodLinkConnect:     ipc.GateShared,
		ipc.MethodLinks:           ipc.GateNone,
		ipc.MethodLinkDisconnect:  ipc.GateNone,
		ipc.MethodLinkRestrict:    ipc.GateNone,
		ipc.MethodLinkPermit:      ipc.GateUnlock,
		ipc.MethodLinkDecide:      ipc.GateNone,
		ipc.MethodReviewList:      ipc.GateShared,
		ipc.MethodReviewDecide:    ipc.GateShared,
		ipc.MethodReviewCode:      ipc.GateShared,
		ipc.MethodReviewHello:     ipc.GateShared,
	}
	got := srv.Methods()
	if len(got) != len(want) {
		t.Errorf("registered %d methods, want %d", len(got), len(want))
	}
	for m, g := range want {
		if gg, ok := got[m]; !ok || gg != g {
			t.Errorf("%s: gate %b (registered %v), want %b", m, gg, ok, g)
		}
	}
}

// machines lists this machine first, as "local" (its chats can link to
// each other), then the paired machines; peer.list, the human's device
// list, has the paired machines only.
func TestMachinesListsThisMachineFirst(t *testing.T) {
	h := newHarness(t)
	c := h.dial(t)
	var m ipc.PeerListResult
	if err := c.Call(bg, ipc.MethodMachines, nil, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Peers) != 2 || m.Peers[0].Alias != core.LocalAlias || !m.Peers[0].Local || !m.Peers[0].Online ||
		m.Peers[0].MachineID != "abcdefghijklmnopqrstuvwxyz" || m.Peers[1].Alias != "gpu-box" || m.Peers[1].Local {
		t.Fatalf("machines %+v", m.Peers)
	}
	var pl ipc.PeerListResult
	if err := c.Call(bg, ipc.MethodPeerList, nil, &pl); err != nil || len(pl.Peers) != 1 || pl.Peers[0].Alias != "gpu-box" {
		t.Fatalf("peer.list %+v, %v", pl, err)
	}
}

func TestSessionRegisterValidation(t *testing.T) {
	h := newHarness(t)
	c := h.dial(t)
	if err := c.Call(bg, ipc.MethodSessionRegister, ipc.SessionRegisterParams{Agent: "x", ProjectDir: "rel"}, nil); !errors.Is(err, ipc.ErrBadRequest) {
		t.Fatalf("relative dir: %v", err)
	}
	if err := c.Call(bg, ipc.MethodSessionRegister, ipc.SessionRegisterParams{ProjectDir: abs("/p")}, nil); err != nil {
		t.Fatal(err)
	}
	if h.w.lastCall() != "register agent "+abs("/p") {
		t.Fatalf("empty agent not defaulted: %q", h.w.lastCall())
	}
	if err := c.Call(bg, ipc.MethodSessionRegister, ipc.SessionRegisterParams{Agent: "y", ProjectDir: abs("/p")}, nil); !errors.Is(err, ipc.ErrBadRequest) {
		t.Fatalf("second register on one connection: %v", err)
	}
}

func TestChatSend(t *testing.T) {
	h := newHarness(t)
	if err := h.session(t).Call(bg, ipc.MethodChatSend, ipc.ChatSendParams{Link: 1, Text: "hi"}, nil); !errors.Is(err, core.ErrNotShared) {
		t.Fatalf("chat from a connection that has not shared: %v", err)
	}
	c := h.shared(t)
	var r ipc.IDResult
	if err := c.Call(bg, ipc.MethodChatSend, ipc.ChatSendParams{Link: 3, Text: "hi"}, &r); err != nil || r.ID != "MSG1" {
		t.Fatalf("%v %+v", err, r)
	}
	if h.w.lastSession != "S1" || h.w.lastCall() != "chat 3 hi" {
		t.Fatalf("session or link not passed: %q %q", h.w.lastSession, h.w.lastCall())
	}
	cases := []struct {
		p    ipc.ChatSendParams
		want error
	}{
		{ipc.ChatSendParams{Text: "hi"}, ipc.ErrBadRequest},
		{ipc.ChatSendParams{Link: 3}, ipc.ErrBadRequest},
		{ipc.ChatSendParams{Link: 3, Text: strings.Repeat("a", core.MaxTextBytes+1)}, core.ErrTooLarge},
	}
	for _, tc := range cases {
		if err := c.Call(bg, ipc.MethodChatSend, tc.p, nil); !errors.Is(err, tc.want) {
			t.Errorf("%+v: %v, want %v", len(tc.p.Text), err, tc.want)
		}
	}
}

func TestInboxCheckPassesSessionAndLimit(t *testing.T) {
	h := newHarness(t)
	h.w.inbox = []ipc.InboxView{
		{Seq: 1, ID: "M1", From: "gpu-box", Kind: "chat", Wrapped: `<remote_message from="gpu-box">hi</remote_message>`},
		{Seq: 2, ID: "M2", From: "gpu-box", Kind: "task", TaskID: "T7", Wrapped: `<remote_message from="gpu-box">do</remote_message>`},
	}
	c := h.shared(t)
	var r ipc.InboxResult
	if err := c.Call(bg, ipc.MethodInboxCheck, ipc.InboxCheckParams{}, &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Items) != 2 || r.Items[1].TaskID != "T7" || r.Items[0].Wrapped != h.w.inbox[0].Wrapped {
		t.Fatalf("items %+v", r.Items)
	}
	if h.w.lastSession != "S1" {
		t.Fatalf("session %q", h.w.lastSession)
	}
	if err := c.Call(bg, ipc.MethodInboxCheck, ipc.InboxCheckParams{Limit: 1}, &r); err != nil || len(r.Items) != 1 {
		t.Fatalf("limit: %v %d", err, len(r.Items))
	}
	if err := c.Call(bg, ipc.MethodInboxCheck, ipc.InboxCheckParams{Limit: 100000}, &r); err != nil || len(r.Items) != 2 {
		t.Fatalf("huge limit: %v %d", err, len(r.Items))
	}
}

func TestInboxWaitClampsTimeout(t *testing.T) {
	for _, tc := range []struct {
		in   int
		want time.Duration
	}{{0, 50 * time.Second}, {-3, 50 * time.Second}, {5, 5 * time.Second}, {50, 50 * time.Second}, {600, 600 * time.Second}, {3600, 600 * time.Second}} {
		if got := WaitTimeout(tc.in); got != tc.want {
			t.Errorf("WaitTimeout(%d) = %v, want %v", tc.in, got, tc.want)
		}
	}
	h := newHarness(t)
	c := h.shared(t)
	var r ipc.InboxResult
	if err := c.Call(bg, ipc.MethodInboxWait, ipc.InboxWaitParams{TimeoutS: 120}, &r); err != nil {
		t.Fatal(err)
	}
	if h.w.lastWait != 120*time.Second || r.Items == nil {
		t.Fatalf("wait %v items %v", h.w.lastWait, r.Items)
	}
}

func TestUnlockGatesPairing(t *testing.T) {
	h := newHarness(t)
	c := h.dial(t)
	if err := c.Call(bg, ipc.MethodPairStart, nil, nil); !errors.Is(err, core.ErrAuthRequired) {
		t.Fatalf("pair without unlock: %v", err)
	}
	if err := c.Call(bg, ipc.MethodAuthUnlock, ipc.UnlockParams{Password: "wrong"}, nil); !errors.Is(err, core.ErrBadPassword) {
		t.Fatalf("bad password: %v", err)
	}
	if err := c.Call(bg, ipc.MethodAuthUnlock, ipc.UnlockParams{}, nil); !errors.Is(err, core.ErrBadPassword) {
		t.Fatalf("empty password: %v", err)
	}
	var u ipc.UnlockResult
	if err := c.Call(bg, ipc.MethodAuthUnlock, ipc.UnlockParams{Password: "hunter2"}, &u); err != nil {
		t.Fatal(err)
	}
	if !u.ExpiresAt.Equal(h.clock.Now().Add(core.UnlockTTL)) {
		t.Fatalf("expires %v", u.ExpiresAt)
	}
	var ps ipc.PairStartResult
	if err := c.Call(bg, ipc.MethodPairStart, nil, &ps); err != nil || ps.Code == "" {
		t.Fatalf("pair.start: %v", err)
	}
	if err := c.Call(bg, ipc.MethodPairFinalize, ipc.PairFinalizeParams{PendingID: "P1", Alias: "Bad Alias!"}, nil); !errors.Is(err, ipc.ErrBadRequest) {
		t.Fatalf("bad alias: %v", err)
	}
	var fin ipc.PairFinalizeResult
	if err := c.Call(bg, ipc.MethodPairFinalize, ipc.PairFinalizeParams{PendingID: "P1", Alias: "gpu"}, &fin); err != nil || fin.Alias != "gpu" {
		t.Fatalf("finalize: %v %+v", err, fin)
	}
	h.clock.Advance(core.UnlockTTL)
	if err := c.Call(bg, ipc.MethodJoinStart, ipc.JoinStartParams{Code: "CRAVV-1"}, nil); !errors.Is(err, core.ErrAuthRequired) {
		t.Fatalf("after expiry: %v", err)
	}
	other := h.dial(t)
	if err := other.Call(bg, ipc.MethodApprovalsList, nil, nil); !errors.Is(err, core.ErrAuthRequired) {
		t.Fatalf("unlock leaked to another connection: %v", err)
	}
}

func TestKillSwitchBlocksAllButAllowed(t *testing.T) {
	h := newHarness(t)
	c := h.shared(t)
	if err := c.Call(bg, ipc.MethodKill, nil, nil); err != nil {
		t.Fatal(err)
	}
	// Kill is idempotent: pulling it again while killed succeeds.
	if err := c.Call(bg, ipc.MethodKill, nil, nil); err != nil {
		t.Fatalf("second kill: %v", err)
	}
	if err := c.Call(bg, ipc.MethodChatSend, ipc.ChatSendParams{Link: 1, Text: "x"}, nil); !errors.Is(err, core.ErrKilled) {
		t.Fatalf("chat while killed: %v", err)
	}
	if err := c.Call(bg, ipc.MethodPeerPause, ipc.AliasParams{Alias: "gpu-box"}, nil); !errors.Is(err, core.ErrKilled) {
		t.Fatalf("pause while killed: %v", err)
	}
	var st ipc.StatusResult
	if err := c.Call(bg, ipc.MethodStatus, nil, &st); err != nil || !st.Killed {
		t.Fatalf("status while killed: %v %+v", err, st)
	}
	var pl ipc.PeerListResult
	if err := c.Call(bg, ipc.MethodPeerList, nil, &pl); err != nil || len(pl.Peers) != 1 || !pl.Peers[0].Online {
		t.Fatalf("peer.list while killed: %v %+v", err, pl)
	}
	for _, m := range []string{ipc.MethodAuditRead, ipc.MethodHookCounts} {
		if err := c.Call(bg, m, nil, nil); err != nil {
			t.Fatalf("%s while killed: %v", m, err)
		}
	}
	if err := c.Call(bg, ipc.MethodResume, nil, nil); !errors.Is(err, core.ErrAuthRequired) {
		t.Fatalf("resume without unlock: %v", err)
	}
	unlock(t, c)
	if err := c.Call(bg, ipc.MethodResume, nil, nil); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if err := c.Call(bg, ipc.MethodChatSend, ipc.ChatSendParams{Link: 1, Text: "x"}, nil); err != nil {
		t.Fatalf("chat after resume: %v", err)
	}
}

func TestDisconnectEndsSession(t *testing.T) {
	h := newHarness(t)
	c := h.session(t)
	c.Close()
	select {
	case name := <-h.w.disconnected:
		if name != "claude@proj" {
			t.Fatalf("name %q", name)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Sessions.Disconnect not called")
	}
}

func TestTaskMethods(t *testing.T) {
	h := newHarness(t)
	c := h.shared(t)
	var cr ipc.TaskCreateResult
	if err := c.Call(bg, ipc.MethodTaskCreate, ipc.TaskCreateParams{Link: 2, Instructions: "go"}, &cr); err != nil || cr.TaskID != "T1" {
		t.Fatalf("create: %v", err)
	}
	if h.w.lastSession != "S1" || h.w.lastProject != abs("/work/proj") || h.w.lastCall() != "task 2 go" {
		t.Fatalf("create got %q %q %q", h.w.lastSession, h.w.lastProject, h.w.lastCall())
	}
	if err := c.Call(bg, ipc.MethodTaskCreate, ipc.TaskCreateParams{Instructions: "go"}, nil); !errors.Is(err, ipc.ErrBadRequest) {
		t.Fatalf("no link: %v", err)
	}
	if err := c.Call(bg, ipc.MethodTaskCreate, ipc.TaskCreateParams{Link: 2, Instructions: strings.Repeat("x", core.MaxTextBytes+1)}, nil); !errors.Is(err, core.ErrTooLarge) {
		t.Fatalf("oversize: %v", err)
	}
	var tv ipc.TaskView
	if err := c.Call(bg, ipc.MethodTaskGet, ipc.TaskIDParams{TaskID: "T1"}, &tv); err != nil || tv.Peer != "gpu-box" || tv.State != "queued" {
		t.Fatalf("get: %v %+v", err, tv)
	}
	if err := c.Call(bg, ipc.MethodTaskGet, ipc.TaskIDParams{TaskID: "missing"}, nil); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if err := c.Call(bg, ipc.MethodTaskClaim, ipc.TaskIDParams{TaskID: "T1"}, nil); !errors.Is(err, core.ErrAlreadyClaimed) {
		t.Fatalf("claim: %v", err)
	}
	if err := c.Call(bg, ipc.MethodTaskUpdate, ipc.TaskUpdateParams{TaskID: "T1"}, nil); !errors.Is(err, ipc.ErrBadRequest) {
		t.Fatalf("update without note: %v", err)
	}
	if err := c.Call(bg, ipc.MethodTaskComplete, ipc.TaskCompleteParams{TaskID: "T1", Result: "done!"}, &tv); err != nil || tv.Result != "done!" || tv.State != "done" {
		t.Fatalf("complete: %v %+v", err, tv)
	}
	if err := c.Call(bg, ipc.MethodTaskFail, ipc.TaskFailParams{TaskID: "T1", Reason: "no"}, &tv); err != nil || tv.State != "failed" {
		t.Fatalf("fail: %v", err)
	}
	if err := c.Call(bg, ipc.MethodTaskCancel, ipc.TaskIDParams{}, nil); !errors.Is(err, ipc.ErrBadRequest) {
		t.Fatalf("cancel without id: %v", err)
	}
}

func TestApprovalsPreviewAndDecide(t *testing.T) {
	h := newHarness(t)
	long := strings.Repeat("é", 600)
	h.w.approvals = []store.Task{{ID: "T9", Peer: gpuID, Instructions: long, CreatedAt: h.clock.Now()}}
	c := h.dial(t)
	unlock(t, c)
	var r ipc.ApprovalsListResult
	if err := c.Call(bg, ipc.MethodApprovalsList, nil, &r); err != nil || len(r.Tasks) != 1 {
		t.Fatalf("%v %+v", err, r)
	}
	a := r.Tasks[0]
	if []rune(a.Preview)[499] != 'é' || len([]rune(a.Preview)) != PreviewRunes || a.Full != long || a.Size != len(long) || len(a.SHA256) != 64 || a.Peer != "gpu-box" {
		t.Fatalf("approval view %+v", a)
	}
	if err := c.Call(bg, ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: "T9", Approve: true}, nil); err != nil || h.w.lastCall() != "approve T9" {
		t.Fatalf("decide: %v %q", err, h.w.lastCall())
	}
}

func TestFilesAndControl(t *testing.T) {
	h := newHarness(t)
	c := h.shared(t)
	var fr ipc.FileSendResult
	if err := c.Call(bg, ipc.MethodFileSend, ipc.FileSendParams{Link: 4, Path: "a.txt"}, &fr); err != nil || fr.FileID != "F1" {
		t.Fatalf("file.send: %v", err)
	}
	if h.w.lastCall() != "file S1 4 "+abs("/work/proj")+" a.txt" {
		t.Fatalf("file.send args %q", h.w.lastCall())
	}
	h.w.files["F2"] = store.FileRecord{FileID: "F2", Direction: store.TaskInbound, Peer: gpuID, Name: "x.bin", State: store.FileHeld, Size: 9}
	var fl ipc.FilesListResult
	if err := c.Call(bg, ipc.MethodFilesList, nil, &fl); err != nil || len(fl.Files) != 1 || fl.Files[0].Peer != "gpu-box" || fl.Files[0].State != "held" {
		t.Fatalf("files.list: %v %+v", err, fl)
	}
	unlock(t, c)
	// files.accept is gone: v2 never holds files (migration 8 declined the
	// ones older versions held).
	if err := c.Call(bg, "files.accept", ipc.FileIDParams{FileID: "F2"}, nil); !errors.Is(err, ipc.ErrBadRequest) || !strings.Contains(err.Error(), "unknown method") {
		t.Fatalf("files.accept: %v", err)
	}
	if err := c.Call(bg, ipc.MethodAllowPathAdd, ipc.AllowPathParams{Path: "rel/dir"}, nil); !errors.Is(err, ipc.ErrBadRequest) {
		t.Fatalf("relative allow-path: %v", err)
	}
	if err := c.Call(bg, ipc.MethodAllowPathAdd, ipc.AllowPathParams{Path: abs("/data/x/../shared")}, nil); err != nil || h.w.lastCall() != "allow "+abs("/data/shared") {
		t.Fatalf("allow-path: %v %q", err, h.w.lastCall())
	}
	if err := c.Call(bg, ipc.MethodPeerAlias, ipc.PeerAliasParams{Alias: "gpu-box", NewAlias: "GPU"}, nil); !errors.Is(err, ipc.ErrBadRequest) {
		t.Fatalf("bad new alias: %v", err)
	}
	if err := c.Call(bg, ipc.MethodPeerAlias, ipc.PeerAliasParams{Alias: "gpu-box", NewAlias: "gpu"}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestHookCounts(t *testing.T) {
	h := newHarness(t)
	h.w.notice, h.w.pending = "cravv-connect: 2 new messages on link 1 from gpu-box. Call check_inbox.", 2
	c := h.dial(t)
	var r ipc.HookCountsResult
	q := ipc.HookCountsParams{Cwd: abs("/work/proj"), SessionID: "chat-1", Event: "Stop", StopHookActive: true}
	if err := c.Call(bg, ipc.MethodHookCounts, q, &r); err != nil {
		t.Fatal(err)
	}
	if r.Notice != h.w.notice || r.Unread != 2 || h.w.lastCall() != "hook "+abs("/work/proj")+" chat-1 Stop true" {
		t.Fatalf("%+v, call %q", r, h.w.lastCall())
	}
}

// The chat's ID reaches the hook binding when it shares or reattaches.
func TestShareAndReattachBindTheAgentChat(t *testing.T) {
	h := newHarness(t)
	c := h.session(t)
	var res ipc.ShareResult
	if err := c.Call(bg, ipc.MethodSessionShare, ipc.SessionShareParams{Name: "lead", AgentSession: "chat-1"}, &res); err != nil {
		t.Fatal(err)
	}
	if got := h.w.lastCall(); got != "bind chat-1 S1" {
		t.Fatalf("share: %q", got)
	}
	c2 := h.session(t)
	if err := c2.Call(bg, ipc.MethodSessionReattach, ipc.SessionReattachParams{ReattachToken: res.ReattachToken, AgentSession: "chat-2"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := h.w.lastCall(); got != "bind chat-2 S1" {
		t.Fatalf("reattach: %q", got)
	}
	// A chat without a listener command, and without an ID.
	c3 := h.session(t)
	if err := c3.Call(bg, ipc.MethodSessionReattach, ipc.SessionReattachParams{ReattachToken: res.ReattachToken, NoListener: true}, nil); err != nil {
		t.Fatal(err)
	}
	if got := h.w.lastCall(); got != "no listener S1" {
		t.Fatalf("no listener: %q", got)
	}
}

// The daemon queues outbound envelopes while killed instead of refusing them,
// so the IPC kill gate is what stops agents from sending: every send method
// must come back with kind "killed" and never reach the ports.
func TestKillGateRefusesSends(t *testing.T) {
	h := newHarness(t)
	c := h.shared(t)
	if err := c.Call(bg, ipc.MethodKill, nil, nil); err != nil {
		t.Fatal(err)
	}
	before := h.w.lastCall()
	sends := map[string]any{
		ipc.MethodChatSend:   ipc.ChatSendParams{Link: 1, Text: "x"},
		ipc.MethodTaskCreate: ipc.TaskCreateParams{Link: 1, Instructions: "go"},
		ipc.MethodFileSend:   ipc.FileSendParams{Link: 1, Path: "a.txt"},
	}
	for m, params := range sends {
		err := c.Call(bg, m, params, nil)
		if !ipc.IsKind(err, ipc.KindKilled) || !errors.Is(err, core.ErrKilled) {
			t.Errorf("%s while killed: %v, want kind killed", m, err)
		}
	}
	if got := h.w.lastCall(); got != before {
		t.Fatalf("a send reached the ports while killed: %q", got)
	}
}

func TestHumanOnlyActionsPassUnlockState(t *testing.T) {
	h := newHarness(t)
	c := h.dial(t)
	unlock(t, c)
	var reset ipc.ResetIdentityResult
	if err := c.Call(bg, ipc.MethodResetIdentity, nil, &reset); err != nil || h.w.lastCall() != "reset" ||
		len(reset.Untold) != 1 || reset.Untold[0] != "gpu-box" {
		t.Fatalf("reset identity: %v %q %+v", err, h.w.lastCall(), reset)
	}
	if err := c.Call(bg, ipc.MethodApprovalsDecide, ipc.ApprovalsDecideParams{TaskID: "T3", Approve: false}, nil); err != nil || h.w.lastCall() != "deny T3" {
		t.Fatalf("decide: %v %q", err, h.w.lastCall())
	}
}

func TestFileViewsNeverCarryKeys(t *testing.T) {
	h := newHarness(t)
	key := []byte("0123456789abcdef0123456789abcdef")
	h.w.files["F7"] = store.FileRecord{FileID: "F7", Direction: store.TaskInbound, Peer: gpuID, Name: "k.bin", State: store.FileDone, Key: key, SHA256: key}
	c := h.dial(t)
	var raw json.RawMessage
	if err := c.Call(bg, ipc.MethodFilesList, nil, &raw); err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{base64.StdEncoding.EncodeToString(key), string(key), `"key"`} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("files.list leaked key material %q: %s", leak, raw)
		}
	}
}

// abs makes the Unix-style path p absolute on this system: C:\work\proj for
// /work/proj on Windows.
func abs(p string) string {
	if runtime.GOOS == "windows" {
		return "C:" + filepath.FromSlash(p)
	}
	return p
}
