package daemon

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cookwithcravv/cravv-connect/internal/core"
	"github.com/cookwithcravv/cravv-connect/internal/privfile"
	"github.com/cookwithcravv/cravv-connect/internal/store"
)

// wakeFileName matches the files the MCP server hands wake tokens over in
// (mcpserver.WriteWakeFile).
var wakeFileName = regexp.MustCompile(`^wake-[0-9a-f]{32}$`)

// maxWakeFile is more than any wake file holds.
const maxWakeFile = 1024

// removeLeftoverWakeFiles deletes wake files from before start, the time of
// this cleanup (part of the daemon's start), whose token no longer belongs to
// a session that is open or away. Only Windows needs it: it
// may end the MCP server without warning, and then nothing removes its file. A
// file that cannot be checked stays.
func removeLeftoverWakeFiles(ctx context.Context, goos, home string, start time.Time, sessions store.SharedSessionStore, log *slog.Logger) {
	if goos != "windows" || home == "" {
		return
	}
	dir := filepath.Join(home, "wake")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Warn("look for leftover wake files", "err", err)
		}
		return
	}
	for _, e := range entries {
		if !wakeFileName.MatchString(e.Name()) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		token, modified, err := readWakeFile(path)
		if err != nil || !modified.Before(start) {
			continue
		}
		if _, err := sessions.SharedByWakeHash(ctx, hashToken(token)); !errors.Is(err, core.ErrNotFound) {
			continue
		}
		if err := os.Remove(path); err != nil {
			log.Warn("remove a leftover wake file", "err", err)
		}
	}
}

// readWakeFile closes the file before it returns: Windows does not reliably
// delete an open one.
func readWakeFile(path string) (token string, modified time.Time, err error) {
	f, err := privfile.OpenOwned(path)
	if err != nil {
		return "", time.Time{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", time.Time{}, err
	}
	b, err := io.ReadAll(io.LimitReader(f, maxWakeFile))
	return strings.TrimSpace(string(b)), fi.ModTime(), err
}
