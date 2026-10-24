package daemon

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/core"
)

// LocalBlobs is the blob store of same-machine links: the relay's blob calls
// over a private folder (~/.cravv-connect/localblobs), so files between two
// chats on this machine go through the same chunking, encryption and
// verification as files between machines, with no relay. Each blob is a
// folder named by its ID holding a meta file and one file per chunk.
type LocalBlobs struct {
	dir   string
	clock core.Clock
}

// NewLocalBlobs returns the store over dir (created on first use).
func NewLocalBlobs(dir string, clock core.Clock) *LocalBlobs {
	return &LocalBlobs{dir: dir, clock: clock}
}

var errNoLocalBlob = errors.New("local blob not found")

// Create makes an empty blob for chunks chunks. The recipient key is not
// used: only this daemon reads the folder.
func (b *LocalBlobs) Create(_ context.Context, _ ed25519.PublicKey, size int64, chunks uint32) (string, error) {
	if size < 0 || size > core.MaxFileBytes {
		return "", core.ErrTooLarge
	}
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(b.dir, 0o700); err != nil {
		return "", err
	}
	id := strings.ToLower(core.NewIDAt(b.clock))
	p := filepath.Join(b.dir, id)
	if err := os.Mkdir(p, 0o700); err != nil {
		return "", err
	}
	meta := fmt.Sprintf("%d %d", chunks, b.clock.Now().UnixMilli())
	if err := os.WriteFile(filepath.Join(p, "meta"), []byte(meta), 0o600); err != nil {
		os.RemoveAll(p)
		return "", err
	}
	return id, nil
}

// meta reads a blob's chunk count and creation time.
func (b *LocalBlobs) meta(id string) (uint32, time.Time, error) {
	if !core.ValidBlobID(id) {
		return 0, time.Time{}, errNoLocalBlob
	}
	raw, err := os.ReadFile(filepath.Join(b.dir, id, "meta"))
	if err != nil {
		return 0, time.Time{}, errNoLocalBlob
	}
	chunks, created, ok := strings.Cut(string(raw), " ")
	n, err1 := strconv.ParseUint(chunks, 10, 32)
	ms, err2 := strconv.ParseInt(created, 10, 64)
	if !ok || err1 != nil || err2 != nil {
		return 0, time.Time{}, errNoLocalBlob
	}
	return uint32(n), time.UnixMilli(ms), nil
}

func (b *LocalBlobs) chunkPath(id string, n uint32) (string, error) {
	chunks, _, err := b.meta(id)
	if err != nil {
		return "", err
	}
	if n >= chunks {
		return "", fmt.Errorf("chunk %d of a %d-chunk blob", n, chunks)
	}
	return filepath.Join(b.dir, id, strconv.FormatUint(uint64(n), 10)), nil
}

// PutChunk stores chunk n.
func (b *LocalBlobs) PutChunk(_ context.Context, id string, n uint32, data []byte) error {
	p, err := b.chunkPath(id, n)
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o600)
}

// GetChunk returns chunk n.
func (b *LocalBlobs) GetChunk(_ context.Context, id string, n uint32) ([]byte, error) {
	p, err := b.chunkPath(id, n)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("chunk %d: %w", n, errNoLocalBlob)
	}
	return data, nil
}

// Delete removes the blob.
func (b *LocalBlobs) Delete(_ context.Context, id string) error {
	if !core.ValidBlobID(id) {
		return errNoLocalBlob
	}
	return os.RemoveAll(filepath.Join(b.dir, id))
}

// PurgeBefore deletes blobs created before t (nobody fetched them), like
// the relay's blob expiry.
func (b *LocalBlobs) PurgeBefore(t time.Time) (int, error) {
	ents, err := os.ReadDir(b.dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range ents {
		_, created, err := b.meta(e.Name())
		if err != nil || !created.Before(t) {
			continue // not a blob (or one being created), or still fresh
		}
		if err := os.RemoveAll(filepath.Join(b.dir, e.Name())); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
