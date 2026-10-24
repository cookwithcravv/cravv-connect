package daemon

import (
	"context"
	"fmt"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

// getTask returns the only task with this ID, whatever its peer (tasks are
// keyed by peer and ID; a test that does not link two local sessions has
// one row per ID).
func getTask(ctx context.Context, st store.TaskStore, id string) (store.Task, error) {
	ts, err := st.ListTasks(ctx, store.TaskFilter{ID: id})
	if err != nil {
		return store.Task{}, err
	}
	switch len(ts) {
	case 0:
		return store.Task{}, core.ErrNotFound
	case 1:
		return ts[0], nil
	}
	return store.Task{}, fmt.Errorf("%d tasks with ID %s", len(ts), id)
}

// getFile returns the only file record with this ID, whatever its peer.
func getFile(ctx context.Context, st store.FileStore, id string) (store.FileRecord, error) {
	fs, err := st.ListFiles(ctx)
	if err != nil {
		return store.FileRecord{}, err
	}
	var out []store.FileRecord
	for _, f := range fs {
		if f.FileID == id {
			out = append(out, f)
		}
	}
	switch len(out) {
	case 0:
		return store.FileRecord{}, core.ErrNotFound
	case 1:
		return out[0], nil
	}
	return store.FileRecord{}, fmt.Errorf("%d files with ID %s", len(out), id)
}
