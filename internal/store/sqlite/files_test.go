package sqlite

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

func testFile(id string, dir store.TaskDirection, peer core.MachineID, st store.FileState, size int64, created time.Time) store.FileRecord {
	return store.FileRecord{
		FileID: id, Direction: dir, Peer: peer, MsgID: "m-" + id, BlobID: "b-" + id, Name: id + ".bin",
		Size: size, Chunks: 3, SHA256: bytes.Repeat([]byte{1}, 32), Key: bytes.Repeat([]byte{2}, 32),
		State: st, CreatedAt: created,
	}
}

func TestFileRoundTripAndUpdate(t *testing.T) {
	ctx := context.Background()
	fs := newTestDB(t)
	f := testFile("f1", store.TaskInbound, "A", store.FileOffered, 100, t0)
	f.TaskID = "t1"
	if err := fs.PutFile(ctx, f); err != nil {
		t.Fatal(err)
	}
	got, err := fs.GetFile(ctx, "A", "f1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Chunks != 3 || got.TaskID != "t1" || !bytes.Equal(got.Key, f.Key) || !bytes.Equal(got.SHA256, f.SHA256) ||
		got.BlobID != "b-f1" || got.MsgID != "m-f1" || !got.CreatedAt.Equal(t0) {
		t.Fatalf("round trip = %+v", got)
	}
	up, err := fs.UpdateFile(ctx, "A", "f1", func(r *store.FileRecord) error {
		r.State = store.FileDownloading
		r.NextChunk = 2
		r.Attempts = 1
		r.LocalPath = "/x/files/a/m-f1-f1.bin"
		return nil
	})
	if err != nil || up.State != store.FileDownloading || up.NextChunk != 2 {
		t.Fatalf("UpdateFile = %+v, %v", up, err)
	}
	got, _ = fs.GetFile(ctx, "A", "f1")
	if got.NextChunk != 2 || got.Attempts != 1 || got.LocalPath != "/x/files/a/m-f1-f1.bin" {
		t.Fatalf("after update = %+v", got)
	}
	boom := errors.New("boom")
	if _, err := fs.UpdateFile(ctx, "A", "f1", func(r *store.FileRecord) error { r.State = store.FileFailed; return boom }); !errors.Is(err, boom) {
		t.Fatalf("mutate error = %v", err)
	}
	if got, _ = fs.GetFile(ctx, "A", "f1"); got.State != store.FileDownloading {
		t.Fatalf("aborted update written: %s", got.State)
	}
	if _, err := fs.UpdateFile(ctx, "A", "missing", func(*store.FileRecord) error { return nil }); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("missing UpdateFile err = %v", err)
	}
	if _, err := fs.GetFile(ctx, "A", "missing"); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("missing GetFile err = %v", err)
	}
}

func TestListFilesByState(t *testing.T) {
	ctx := context.Background()
	fs := newTestDB(t)
	for _, f := range []store.FileRecord{
		testFile("f2", store.TaskInbound, "A", store.FileHeld, 1, t0.Add(time.Second)),
		testFile("f1", store.TaskInbound, "A", store.FileOffered, 1, t0),
		testFile("f3", store.TaskOutbound, "B", store.FileSent, 1, t0.Add(2*time.Second)),
	} {
		if err := fs.PutFile(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	ids := func(states ...store.FileState) []string {
		list, err := fs.ListFiles(ctx, states...)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, len(list))
		for i, f := range list {
			out[i] = f.FileID
		}
		return out
	}
	if got := ids(); !equalStrings(got, []string{"f1", "f2", "f3"}) {
		t.Fatalf("all = %v", got)
	}
	if got := ids(store.FileHeld, store.FileSent); !equalStrings(got, []string{"f2", "f3"}) {
		t.Fatalf("held+sent = %v", got)
	}
}

func TestInboundBytesCountsOnlyInboundDownloadingOrRecentDone(t *testing.T) {
	ctx := context.Background()
	fs := newTestDB(t)
	for _, f := range []store.FileRecord{
		testFile("dl-old", store.TaskInbound, "A", store.FileDownloading, 1000, t0.Add(-time.Hour)),
		testFile("done", store.TaskInbound, "A", store.FileDone, 200, t0),
		testFile("done-old", store.TaskInbound, "A", store.FileDone, 3000, t0.Add(-time.Minute)),
		testFile("held", store.TaskInbound, "A", store.FileHeld, 50000, t0),
		testFile("failed", store.TaskInbound, "A", store.FileFailed, 70000, t0),
		testFile("offered", store.TaskInbound, "A", store.FileOffered, 80000, t0),
		testFile("out", store.TaskOutbound, "A", store.FileSent, 90000, t0),
		testFile("other-peer", store.TaskInbound, "B", store.FileDone, 7, t0),
	} {
		if err := fs.PutFile(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	n, err := fs.InboundBytes(ctx, "A", t0)
	if err != nil || n != 1200 {
		t.Fatalf("InboundBytes(A, t0) = %d, %v; want 1200 (downloading + done since t0)", n, err)
	}
	if n, _ := fs.InboundBytes(ctx, "A", t0.Add(-time.Minute)); n != 4200 {
		t.Fatalf("InboundBytes(A, t0-1m) = %d, want 4200", n)
	}
	if n, _ := fs.InboundBytes(ctx, "nobody", t0); n != 0 {
		t.Fatalf("InboundBytes(nobody) = %d", n)
	}
}

func TestPurgeFilesBeforeKeepsActiveRecords(t *testing.T) {
	ctx := context.Background()
	fs := newTestDB(t)
	old := t0.Add(-time.Hour)
	for _, f := range []store.FileRecord{
		testFile("done-old", store.TaskInbound, "A", store.FileDone, 1, old),
		testFile("failed-old", store.TaskInbound, "A", store.FileFailed, 1, old),
		testFile("declined-old", store.TaskInbound, "A", store.FileDeclined, 1, old),
		testFile("sent-old", store.TaskOutbound, "A", store.FileSent, 1, old),
		testFile("out-failed-old", store.TaskOutbound, "A", store.FileFailed, 1, old),
		testFile("held-old", store.TaskInbound, "A", store.FileHeld, 1, old),
		testFile("dl-old", store.TaskInbound, "A", store.FileDownloading, 1, old),
		testFile("up-old", store.TaskOutbound, "A", store.FileUploading, 1, old),
		testFile("done-new", store.TaskInbound, "A", store.FileDone, 1, t0),
	} {
		if err := fs.PutFile(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	n, err := fs.PurgeFilesBefore(ctx, t0)
	if err != nil || n != 5 {
		t.Fatalf("PurgeFilesBefore = %d, %v; want 5", n, err)
	}
	left, _ := fs.ListFiles(ctx)
	var ids []string
	for _, f := range left {
		ids = append(ids, f.FileID)
	}
	slices.Sort(ids)
	if want := []string{"dl-old", "done-new", "held-old", "up-old"}; !slices.Equal(ids, want) {
		t.Fatalf("left = %v, want %v", ids, want)
	}
}

func TestFileLinkFieldsRoundTrip(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	f := store.FileRecord{FileID: "F1", Direction: store.TaskInbound, Peer: "m1", Name: "a.txt", State: store.FileHeld,
		LinkID: "L1", Session: "S1", CreatedAt: t0}
	if err := db.PutFile(ctx, f); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetFile(ctx, "m1", "F1")
	if err != nil || got.LinkID != "L1" || got.Session != "S1" {
		t.Fatalf("GetFile = %+v, %v", got, err)
	}
}
