package daemon

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/core"
)

// The local blob store stands in for the relay's blobs on same-machine
// links: same calls, chunks kept in a private folder, IDs a relay could
// issue, and nothing outside its folder can be named.
func TestLocalBlobs(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "localblobs")
	clock := core.NewFakeClock(testEpoch)
	b := NewLocalBlobs(dir, clock)
	id, err := b.Create(ctx, nil, 10, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !core.ValidBlobID(id) {
		t.Fatalf("blob id %q", id)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("folder %v, %v", fi, err)
	}
	for n, data := range [][]byte{[]byte("chunk zero"), []byte("one")} {
		if err := b.PutChunk(ctx, id, uint32(n), data); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.PutChunk(ctx, id, 2, []byte("x")); err == nil {
		t.Fatal("stored a chunk past the end")
	}
	got, err := b.GetChunk(ctx, id, 1)
	if err != nil || !bytes.Equal(got, []byte("one")) {
		t.Fatalf("GetChunk = %q, %v", got, err)
	}
	if _, err := b.GetChunk(ctx, id, 5); err == nil {
		t.Fatal("read a missing chunk")
	}
	for _, bad := range []string{"", "../x", "ABC", "a/b", ".."} {
		if _, err := b.GetChunk(ctx, bad, 0); err == nil {
			t.Fatalf("read blob %q", bad)
		}
		if err := b.PutChunk(ctx, bad, 0, []byte("x")); err == nil {
			t.Fatalf("wrote blob %q", bad)
		}
	}
	if err := b.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := b.GetChunk(ctx, id, 0); err == nil {
		t.Fatal("read a deleted blob")
	}

	// Blobs nobody fetched expire like the relay's.
	old, _ := b.Create(ctx, nil, 1, 1)
	clock.Advance(core.BlobTTL + time.Minute)
	fresh, _ := b.Create(ctx, nil, 1, 1)
	if n, err := b.PurgeBefore(clock.Now().Add(-core.BlobTTL)); err != nil || n != 1 {
		t.Fatalf("purged %d, %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(dir, old)); !os.IsNotExist(err) {
		t.Fatalf("old blob kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, fresh)); err != nil {
		t.Fatalf("fresh blob purged: %v", err)
	}
}
