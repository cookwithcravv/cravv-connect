package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/cookwithcravv/cravv-connect/internal/audit"
	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/pathguard"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

// AllowPaths holds the extra folders a human allowed for send_file
// (`cravv-connect allow-path <dir>`, password-gated) and
// checks outbound paths against them plus the session's project folder.
type AllowPaths struct {
	mu       sync.Mutex
	settings store.SettingsStore
	audit    audit.Logger
}

// NewAllowPaths builds an AllowPaths over the settings store.
func NewAllowPaths(settings store.SettingsStore, lg audit.Logger) *AllowPaths {
	if lg == nil {
		lg = audit.Nop{}
	}
	return &AllowPaths{settings: settings, audit: lg}
}

// List returns the allowed extra roots.
func (a *AllowPaths) List(ctx context.Context) ([]string, error) {
	raw, ok, err := a.settings.GetSetting(ctx, store.SettingAllowPaths)
	if err != nil || !ok || raw == "" {
		return nil, err
	}
	var roots []string
	if err := json.Unmarshal([]byte(raw), &roots); err != nil {
		return nil, fmt.Errorf("decode %s: %w", store.SettingAllowPaths, err)
	}
	return roots, nil
}

// Add allows an existing directory as an extra send_file root. It is a
// human-only action: unlocked must be true (set by the IPC layer after
// auth.unlock), otherwise core.ErrAuthRequired.
func (a *AllowPaths) Add(ctx context.Context, dir string, unlocked bool) error {
	if !unlocked {
		return core.ErrAuthRequired
	}
	real, err := a.Resolve(dir)
	if err != nil {
		return err
	}
	return a.store(ctx, real)
}

// AddResolved is Add for a folder a person approved by its resolved path:
// it stores exactly dir, and refuses one that leads somewhere else by now.
func (a *AllowPaths) AddResolved(ctx context.Context, dir string, unlocked bool) error {
	if !unlocked {
		return core.ErrAuthRequired
	}
	real, err := a.Resolve(dir)
	if err != nil {
		return err
	}
	if real != dir {
		return fmt.Errorf("%w: %s now leads to %s", ErrFolderMoved, dir, real)
	}
	return a.store(ctx, dir)
}

// ErrFolderMoved: the folder is no longer the one that was approved.
var ErrFolderMoved = errors.New("the folder changed after it was approved")

// Resolve returns the folder dir leads to, with every link followed.
func (a *AllowPaths) Resolve(dir string) (string, error) {
	real, err := resolveFolder(dir)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("%s is not a directory", real)
	}
	return real, nil
}

// resolveFolder is the one place that decides where a folder leads. RealPath
// also follows Windows junctions, which filepath.EvalSymlinks does not.
func resolveFolder(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return pathguard.RealPath(abs)
}

func (a *AllowPaths) store(ctx context.Context, real string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	roots, err := a.List(ctx)
	if err != nil {
		return err
	}
	if slices.Contains(roots, real) {
		return nil
	}
	roots = append(roots, real)
	b, err := json.Marshal(roots)
	if err != nil {
		return err
	}
	if err := a.settings.SetSetting(ctx, store.SettingAllowPaths, string(b)); err != nil {
		return err
	}
	_ = a.audit.Record(audit.Event{Type: audit.EvAllowPath, Detail: map[string]any{"path": real}})
	return nil
}

// Check applies pathguard's outbound rules with the current extra roots.
func (a *AllowPaths) Check(ctx context.Context, projectDir, path string) (string, os.FileInfo, error) {
	roots, err := a.List(ctx)
	if err != nil {
		return "", nil, err
	}
	return pathguard.NewOutbound(roots).Check(projectDir, path)
}

// OpenInFolder is Open without the extra roots: only files inside folder.
// A managed run sends from its offered folder and nowhere else.
func (a *AllowPaths) OpenInFolder(folder, path string) (*os.File, os.FileInfo, error) {
	return pathguard.NewOutbound(nil).Open(folder, path)
}

// Open applies the same rules as Check and opens the approved file without
// following symlinks, refusing a file with more than one hard link. The
// caller reads at most info.Size() bytes and closes the file.
func (a *AllowPaths) Open(ctx context.Context, projectDir, path string) (*os.File, os.FileInfo, error) {
	roots, err := a.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	return pathguard.NewOutbound(roots).Open(projectDir, path)
}
