//go:build !windows

package sandbox

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Run as a child of the test below, this is a daemon with one agent run open.
func TestSweepHelperDaemon(t *testing.T) {
	if os.Getenv("AGENTD_SWEEP_HELPER") == "" {
		t.Skip("only runs as a child of the sweep test")
	}
	run, err := (&BashExecutor{}).StartEgressRun(nil, "", "/opt/agentd", "/opt/agent", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run.Home, "auth.json"), []byte("login"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _ = os.Stdout.WriteString("home=" + run.Home + "\n")
	select {} // until killed
}

// shortTempDir becomes TMPDIR. t.TempDir is too long: the path of a unix socket
// has a limit.
func shortTempDir(t *testing.T) {
	t.Helper()
	dir, err := os.MkdirTemp("", "b125-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("TMPDIR", dir)
}

// B-125: a start removes what a killed daemon left, and nothing of a live one.
func TestSweepRemovesOnlyAKilledDaemonsRuns(t *testing.T) {
	shortTempDir(t)
	daemon := exec.Command(os.Args[0], "-test.run=^TestSweepHelperDaemon$")
	daemon.Env = append(os.Environ(), "AGENTD_SWEEP_HELPER=1")
	out, err := daemon.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	defer daemon.Process.Kill() //nolint:errcheck // killed below when the test gets there
	home := ""
	for lines := bufio.NewScanner(out); home == "" && lines.Scan(); {
		_, home, _ = strings.Cut(lines.Text(), "home=")
	}
	if home == "" {
		t.Fatal("the child daemon started no run")
	}
	login := filepath.Join(home, "auth.json")

	unmarked, planted := filepath.Join(os.TempDir(), egressRunPrefix+"older"), filepath.Join(os.TempDir(), egressRunPrefix+"planted")
	for _, dir := range []string{unmarked, planted} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Another user could plant this link in a shared TMPDIR, to any file.
	if err := os.Symlink(login, filepath.Join(planted, egressRunLock)); err != nil {
		t.Fatal(err)
	}
	SweepEgressRuns()
	for _, path := range []string{login, unmarked, planted} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("the sweep touched a directory that may be in use: %v", err)
		}
	}

	_ = daemon.Process.Kill()
	_ = daemon.Wait()
	SweepEgressRuns()
	if _, err := os.Stat(filepath.Dir(home)); !os.IsNotExist(err) {
		t.Fatalf("stat %s = %v, want the killed daemon's directory gone", filepath.Dir(home), err)
	}
}

// Another user can swap a directory of theirs for a link once it was listed.
func TestSweepLeavesTheTargetOfALinkPutInPlaceOfADirectory(t *testing.T) {
	shortTempDir(t)
	target, dir := filepath.Join(os.TempDir(), "target"), filepath.Join(os.TempDir(), egressRunPrefix+"swapped")
	for _, path := range []string{filepath.Join(target, egressRunHome), dir} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(target, egressRunLock), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	listed, err := os.Lstat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, dir); err != nil {
		t.Fatal(err)
	}
	sweepRunDir(dir, listed)
	if _, err := os.Stat(filepath.Join(target, egressRunHome)); err != nil {
		t.Fatalf("the sweep followed the link: %v", err)
	}
	// The link itself may be what was looked at; it is not its target either.
	if listed, err = os.Lstat(dir); err != nil {
		t.Fatal(err)
	}
	sweepRunDir(dir, listed)
	if _, err := os.Stat(filepath.Join(target, egressRunHome)); err != nil {
		t.Fatalf("the sweep followed a link it had looked at: %v", err)
	}
}

// An agent can leave a read-only directory in its home, which cannot be removed
// as it is. The mark must outlive that failure, or no later start tries again.
func TestSweepRetriesARunDirectoryItCouldNotRemove(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes a read-only directory")
	}
	shortTempDir(t)
	run, err := (&BashExecutor{}).StartEgressRun(nil, "", "/opt/agentd", "/opt/agent", "")
	if err != nil {
		t.Fatal(err)
	}
	stuck := filepath.Join(run.Home, "readonly")
	if err := os.Mkdir(stuck, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stuck, "auth.json"), []byte("login"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(stuck, 0o500); err != nil {
		t.Fatal(err)
	}
	run.Close()
	SweepEgressRuns()
	if err := os.Chmod(stuck, 0o700); err != nil { //nolint:gosec // a directory needs its x bit
		t.Fatal(err)
	}
	SweepEgressRuns()
	if _, err := os.Stat(filepath.Dir(run.Home)); !os.IsNotExist(err) {
		t.Fatalf("stat %s = %v, want the directory gone once it can be removed", filepath.Dir(run.Home), err)
	}
}
