package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

// Both ends of a same-machine link share task IDs, so a task is keyed by
// (peer, id): the sender's mirror (peer local.b) and the receiver's task
// (peer local.a) are two rows that change independently.
func TestTasksKeyedPerPeer(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	out := store.Task{ID: "T1", Direction: store.TaskOutbound, Peer: core.LocalB, FromSession: "S1", LinkID: "L1",
		State: core.TaskSent, CreatedAt: t0, UpdatedAt: t0}
	in := store.Task{ID: "T1", Direction: store.TaskInbound, Peer: core.LocalA, ToSession: "S2", LinkID: "L1",
		State: core.TaskQueued, CreatedAt: t0, UpdatedAt: t0}
	for _, tk := range []store.Task{out, in} {
		if err := db.PutTask(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := db.GetTask(ctx, core.LocalB, "T1"); err != nil || got.Direction != store.TaskOutbound || got.FromSession != "S1" {
		t.Fatalf("sender row %+v, %v", got, err)
	}
	if got, err := db.GetTask(ctx, core.LocalA, "T1"); err != nil || got.Direction != store.TaskInbound || got.ToSession != "S2" {
		t.Fatalf("receiver row %+v, %v", got, err)
	}
	if _, err := db.GetTask(ctx, "m1", "T1"); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("another peer's task: %v", err)
	}
	if _, err := db.Transition(ctx, core.LocalA, "T1", []core.TaskState{core.TaskQueued}, func(tk *store.Task) error {
		tk.State, tk.ClaimedBy = core.TaskClaimed, "S2"
		tk.Peer = "m1" // the mutate func may not move the row to another peer
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.GetTask(ctx, core.LocalB, "T1"); got.State != core.TaskSent {
		t.Fatalf("the transition touched the sender's row: %+v", got)
	}
	if got, err := db.GetTask(ctx, core.LocalA, "T1"); err != nil || got.State != core.TaskClaimed {
		t.Fatalf("receiver after claim %+v, %v", got, err)
	}
	both, err := db.ListTasks(ctx, store.TaskFilter{ID: "T1"})
	if err != nil || len(both) != 2 {
		t.Fatalf("ListTasks(ID) = %+v, %v", both, err)
	}
	if one, err := db.ListTasks(ctx, store.TaskFilter{ID: "T1", Peer: core.LocalB}); err != nil || len(one) != 1 || one[0].Direction != store.TaskOutbound {
		t.Fatalf("ListTasks(ID, Peer) = %+v, %v", one, err)
	}
}

func TestFilesKeyedPerPeer(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	out := testFile("F1", store.TaskOutbound, core.LocalB, store.FileSent, 10, t0)
	in := testFile("F1", store.TaskInbound, core.LocalA, store.FileDownloading, 10, t0)
	for _, f := range []store.FileRecord{out, in} {
		if err := db.PutFile(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.UpdateFile(ctx, core.LocalA, "F1", func(f *store.FileRecord) error {
		f.State = store.FileDone
		f.Peer = "m1"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := db.GetFile(ctx, core.LocalB, "F1"); err != nil || got.State != store.FileSent || got.Direction != store.TaskOutbound {
		t.Fatalf("sender row %+v, %v", got, err)
	}
	if got, err := db.GetFile(ctx, core.LocalA, "F1"); err != nil || got.State != store.FileDone {
		t.Fatalf("receiver row %+v, %v", got, err)
	}
	if _, err := db.GetFile(ctx, "m1", "F1"); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("another peer's file: %v", err)
	}
	if _, err := db.UpdateFile(ctx, "m1", "F1", func(*store.FileRecord) error { return nil }); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("update of another peer's file: %v", err)
	}
	all, _ := db.ListFiles(ctx)
	if len(all) != 2 {
		t.Fatalf("files %+v", all)
	}
}

// FilesByID finds every record with a file ID (one per peer), through an
// index, so an incoming offer never scans the whole table.
func TestFilesByID(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	for _, f := range []store.FileRecord{
		testFile("F1", store.TaskOutbound, core.LocalB, store.FileSent, 1, t0),
		testFile("F1", store.TaskInbound, core.LocalA, store.FileDone, 1, t0.Add(time.Second)),
		testFile("F2", store.TaskInbound, "m1", store.FileDone, 1, t0),
	} {
		if err := db.PutFile(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.FilesByID(ctx, "F1")
	if err != nil || len(got) != 2 || got[0].Peer != core.LocalB || got[1].Peer != core.LocalA {
		t.Fatalf("FilesByID(F1) = %+v, %v", got, err)
	}
	if got, err := db.FilesByID(ctx, "nope"); err != nil || len(got) != 0 {
		t.Fatalf("FilesByID(nope) = %+v, %v", got, err)
	}
	var plan string
	rows, err := db.sql.QueryContext(ctx, `EXPLAIN QUERY PLAN SELECT `+fileCols+` FROM files WHERE file_id = ?`, "F1")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail + "\n"
	}
	if !strings.Contains(plan, "files_id") {
		t.Fatalf("lookup by file ID does not use the files_id index:\n%s", plan)
	}
}

// DueTo is Due limited to some peers: the send loop delivers same-machine
// items while the relay is offline, however many items wait for it.
func TestOutboxDueTo(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	add := func(id string, to core.MachineID, created time.Time) {
		if err := db.Enqueue(ctx, store.OutboxItem{ID: id, To: to, Envelope: []byte("{}"), NextAttempt: t0, CreatedAt: created}); err != nil {
			t.Fatal(err)
		}
	}
	add("r1", "m1", t0)
	add("l1", core.LocalB, t0.Add(time.Second))
	add("r2", "m1", t0.Add(2*time.Second))
	add("l2", core.LocalA, t0.Add(3*time.Second))
	got, err := db.DueTo(ctx, t0, []core.MachineID{core.LocalA, core.LocalB}, 10)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, it := range got {
		ids = append(ids, it.ID)
	}
	if !slices.Equal(ids, []string{"l1", "l2"}) {
		t.Fatalf("DueTo = %v", ids)
	}
	if got, _ := db.DueTo(ctx, t0, []core.MachineID{core.LocalA, core.LocalB}, 1); len(got) != 1 || got[0].ID != "l1" {
		t.Fatalf("DueTo limit = %+v", got)
	}
	if got, _ := db.DueTo(ctx, t0, nil, 10); len(got) != 0 {
		t.Fatalf("DueTo of no peers = %+v", got)
	}
}

// The rename off "local" never collides with an alias the human already
// uses (aliases are unique): it takes the first free numbered variant.
func TestUpgradeRenamesLocalPeerWithoutCollision(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "store.db")
	raw := openAtVersion(t, path, 9)
	for id, alias := range map[string]string{"mlocal1": "local", "mother1": "peer-mlocal", "mother2": "peer-mlocal-2"} {
		if _, err := raw.ExecContext(ctx, `INSERT INTO peers (machine_id, ik, alias, prekey_json, relay_url, paired_at) VALUES (?, x'00', ?, '{}', '', 1)`, id, alias); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()
	db, err := Open(path)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer db.Close()
	if p, err := db.GetPeer(ctx, "mlocal1"); err != nil || p.Alias != "peer-mlocal-3" {
		t.Fatalf("renamed peer %+v, %v", p, err)
	}
	for id, alias := range map[core.MachineID]string{"mother1": "peer-mlocal", "mother2": "peer-mlocal-2"} {
		if p, _ := db.GetPeer(ctx, id); p.Alias != alias {
			t.Fatalf("%s renamed to %q", id, p.Alias)
		}
	}
}

// Upgrading keys tasks and files by (peer, id), keeps every row, and moves
// a paired machine off the alias "local", which now names this machine.
func TestUpgradeKeysTasksAndFilesPerPeer(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "store.db")
	raw := openAtVersion(t, path, 9)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := raw.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO tasks (id, direction, peer, from_session, to_session, instructions, state,
claimed_by, notes_json, result, result_files_json, files_json, created_at, updated_at, expires_at, link_id)
VALUES ('T1', 'in', 'm1', 'a', 'b', 'x', 'queued', '', '[]', '', '[]', '[]', 1000, 1000, 5000, 'L1')`)
	exec(`INSERT INTO files (file_id, direction, peer, msg_id, blob_id, name, size, chunks, sha256, key,
task_id, state, local_path, next_chunk, attempts, reason, created_at, link_id, session_id)
VALUES ('F1', 'in', 'm1', 'M1', 'b', 'a.txt', 1, 1, x'00', x'00', '', 'done', '/tmp/a', 1, 0, '', 1000, 'L1', 'S1')`)
	exec(`INSERT INTO peers (machine_id, ik, alias, prekey_json, relay_url, paired_at) VALUES ('mlocal', x'00', 'local', '{}', '', 1)`)
	exec(`INSERT INTO peers (machine_id, ik, alias, prekey_json, relay_url, paired_at) VALUES ('mother', x'00', 'other', '{}', '', 1)`)
	raw.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	defer db.Close()
	if got, err := db.GetTask(ctx, "m1", "T1"); err != nil || got.State != core.TaskQueued || got.LinkID != "L1" || got.ToSession != "b" {
		t.Fatalf("task after upgrade %+v, %v", got, err)
	}
	if got, err := db.GetFile(ctx, "m1", "F1"); err != nil || got.State != store.FileDone || got.Session != "S1" || got.MsgID != "M1" {
		t.Fatalf("file after upgrade %+v, %v", got, err)
	}
	if err := db.PutTask(ctx, store.Task{ID: "T1", Direction: store.TaskOutbound, Peer: "m2", State: core.TaskSent, CreatedAt: t0}); err != nil {
		t.Fatalf("same task ID for another peer: %v", err)
	}
	if err := db.PutFile(ctx, testFile("F1", store.TaskOutbound, "m2", store.FileSent, 1, t0)); err != nil {
		t.Fatalf("same file ID for another peer: %v", err)
	}
	if ts, _ := db.ListTasks(ctx, store.TaskFilter{LinkID: "L1"}); len(ts) != 1 {
		t.Fatalf("tasks_link index lost? %+v", ts)
	}
	p, err := db.GetPeer(ctx, "mlocal")
	if err != nil || p.Alias == core.LocalAlias || p.Alias == "" {
		t.Fatalf("peer aliased local after upgrade: %+v, %v", p, err)
	}
	if p, _ := db.GetPeer(ctx, "mother"); p.Alias != "other" {
		t.Fatalf("other peer renamed: %+v", p)
	}
}
