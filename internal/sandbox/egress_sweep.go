package sandbox

import (
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

const (
	egressRunPrefix = "agentd-acp-"
	// egressRunLock is the file in a run's directory that its daemon holds
	// locked while the run lasts.
	egressRunLock = "lock"
	// egressRunHome is the agent's home in it, with the login copy.
	egressRunHome = "home"
)

// lockRunDir marks dir as in use until the returned file is closed or this
// process ends. The file gets its name only once it is locked, so a sweep never
// finds a mark that is not held yet.
func lockRunDir(dir string) (*os.File, error) {
	path := filepath.Join(dir, egressRunLock)
	f, err := os.OpenFile(path+".new", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err = tryLock(f); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("mark the run directory: %w", err)
	}
	return f, nil
}

// SweepEgressRuns removes the run directories, each with a copy of an agent's
// login, that a killed daemon left in TMPDIR (B-125). It leaves one whose lock
// is held, by this or another agentd, and one with no lock file: an agentd from
// before the lock may still be using it.
func SweepEgressRuns() {
	entries, err := os.ReadDir(os.TempDir())
	if err != nil {
		slog.Warn("agent run directories not swept", "error", err)
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), egressRunPrefix) {
			continue
		}
		if listed, err := entry.Info(); err == nil {
			sweepRunDir(filepath.Join(os.TempDir(), entry.Name()), listed)
		}
	}
}

// sweepRunDir removes dir if no daemon holds it. listed is what dir was, itself
// and not a link's target, before it is opened here.
func sweepRunDir(dir string, listed os.FileInfo) {
	root, err := os.OpenRoot(dir) // follows no link inside dir, which another user may have planted
	if err != nil {
		return
	}
	defer root.Close() //nolint:errcheck // nothing was written
	// OpenRoot does follow a link put in dir's own place since it was listed.
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(listed, opened) {
		return
	}
	f, err := root.OpenFile(egressRunLock, os.O_RDWR, 0)
	if err != nil {
		return
	}
	defer f.Close() //nolint:errcheck // nothing was written
	if tryLock(f) != nil {
		return
	}
	if err = emptyRunDir(root); err == nil {
		err = os.Remove(dir) // only ever an empty directory: dir may name another one by now
	}
	if err != nil {
		slog.Warn("agent run directory of a stopped daemon not removed; it holds a login copy", "dir", dir, "error", err)
		return
	}
	slog.Info("removed the agent run directory of a stopped daemon", "dir", dir)
}

// emptyRunDir removes what root holds, the mark last: while it is there, the
// next start tries again.
func emptyRunDir(root *os.Root) error {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == egressRunLock {
			continue
		}
		if err := root.RemoveAll(entry.Name()); err != nil {
			return err
		}
	}
	return root.Remove(egressRunLock)
}
