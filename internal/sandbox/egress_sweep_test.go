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

// B-125: a start removes what a killed daemon left, and nothing of a live one.
func TestSweepRemovesOnlyAKilledDaemonsRuns(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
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
	login := filepath.Join(home, "auth.json")

	unmarked := filepath.Join(os.TempDir(), egressRunPrefix+"older")
	if err := os.Mkdir(unmarked, 0o700); err != nil {
		t.Fatal(err)
	}
	SweepEgressRuns()
	for _, path := range []string{login, unmarked} {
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
