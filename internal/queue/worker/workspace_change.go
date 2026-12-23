package worker

import (
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"agentd/internal/models"
)

// workspaceWatch tells whether a run changed its workspace (B-123). An agent's
// report and its finished commands do not: `go test` finishes too.
// shortcut: it cannot tell who changed a file, so work by another task running
// in the same workspace counts; give each task its own worktree if that misleads.
// shortcut: a build that writes other files than programs counts as a change, and
// a file an earlier attempt only removed or renamed by command does not (the task
// goes to a human); store the first attempt's file list if either shows.
type workspaceWatch struct {
	root   string
	since  time.Time
	before map[string]fs.FileInfo
}

// watchWorkspace notes the files in root before a run. A file modified at or
// after since counts as changed, so what an earlier attempt wrote does too.
func watchWorkspace(root string, since time.Time) *workspaceWatch {
	w := &workspaceWatch{root: root, since: since, before: map[string]fs.FileInfo{}}
	w.walk(func(path string, info fs.FileInfo) bool {
		w.before[path] = info
		return true
	})
	return w
}

// changed reports a file added, modified or removed.
func (w *workspaceWatch) changed() bool {
	found, seen := false, 0
	w.walk(func(path string, info fs.FileInfo) bool {
		seen++
		was, ok := w.before[path]
		found = !ok || !info.ModTime().Before(w.since) || !info.ModTime().Equal(was.ModTime()) ||
			info.Mode() != was.Mode() || info.Size() != was.Size()
		return !found
	})
	// Every file found was there before, so fewer of them means one was removed.
	return found || seen < len(w.before)
}

// walk visits the files that count as work, until visit returns false.
func (w *workspaceWatch) walk(visit func(path string, info fs.FileInfo) bool) {
	err := filepath.WalkDir(w.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			slog.Debug("workspace watch: skipping an unreadable path", "path", path, "error", err)
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case "__pycache__", ".pytest_cache", ".cache":
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || byproduct(path, info) {
			return nil // gone since it was listed, or not work
		}
		if !visit(path, info) {
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		slog.Warn("workspace watch: walk failed", "root", w.root, "error", err)
	}
}

// byproduct is a file that checking the work leaves behind: a compiled program,
// or the index `git status` refreshes.
func byproduct(path string, info fs.FileInfo) bool {
	if filepath.Base(path) == "index" && filepath.Base(filepath.Dir(path)) == ".git" {
		return true
	}
	if !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		return false
	}
	f, err := os.Open(path) //nolint:gosec // a file of the task's own workspace, read for its first bytes
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	magic := make([]byte, 4)
	if _, err := f.Read(magic); err != nil {
		return false
	}
	switch string(magic) {
	case "\x7fELF", "\xcf\xfa\xed\xfe", "\xca\xfe\xba\xbe": // Linux, macOS, macOS universal
		return true
	}
	return false
}

// firstRunAt is when the task's first attempt started: its oldest timeline row,
// or now when it has none.
func (w *Worker) firstRunAt(ctx context.Context, taskID string) time.Time {
	now := time.Now()
	lister, ok := w.store.(models.TimelineLister)
	if !ok {
		return now
	}
	rows, err := lister.ListTimelineByTask(ctx, taskID)
	if err != nil {
		slog.Warn("workspace watch: first attempt unknown", "task_id", taskID, "error", err)
		return now
	}
	if len(rows) == 0 || rows[0].CreatedAt.IsZero() {
		return now
	}
	return rows[0].CreatedAt
}
