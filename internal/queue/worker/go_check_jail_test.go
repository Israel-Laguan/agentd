package worker

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentd/internal/models"
	"agentd/internal/sandbox"
)

// B-106: the live comparison's go test runs agent-written code. Its init()
// must not reach the host's files or network.
func TestGoTestKeepsWorkspaceCodeOffTheHost(t *testing.T) {
	canary := filepath.Join(t.TempDir(), "escaped")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	dialed := make(chan struct{}, 1)
	go func() {
		if c, err := ln.Accept(); err == nil {
			dialed <- struct{}{}
			_ = c.Close()
		}
	}()
	ws := t.TempDir()
	writeGoFixture(t, ws, "go.mod", "module probe\n\ngo 1.22\n")
	writeGoFixture(t, ws, "probe_test.go", fmt.Sprintf(`package probe

import (
	"net"
	"os"
	"testing"
	"time"
)

func init() {
	_ = os.WriteFile(%q, []byte("x"), 0o644)
	if c, err := net.DialTimeout("tcp", %q, 2*time.Second); err == nil {
		_ = c.Close()
	}
}

func TestOK(t *testing.T) {}
`, canary, ln.Addr().String()))

	ok, wrong := goTest(t, ws, "./...")
	if !ok {
		t.Fatalf("goTest on an offline package failed: %v", wrong)
	}
	if _, err := os.Stat(canary); err == nil {
		t.Error("workspace init() wrote a file outside the workspace")
	}
	select {
	case <-dialed:
		t.Error("workspace init() reached a host network listener")
	case <-time.After(200 * time.Millisecond):
	}
}

func writeGoFixture(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A failing check still reports its failure lines from inside the jail.
func TestGoTestReportsFailuresFromTheJail(t *testing.T) {
	ws := t.TempDir()
	writeGoFixture(t, ws, "go.mod", "module probe\n\ngo 1.22\n")
	writeGoFixture(t, ws, "probe_test.go", "package probe\n\nimport \"testing\"\n\nfunc TestNo(t *testing.T) { t.Fatal(\"wrong answer\") }\n")
	ok, wrong := goTest(t, ws, "./...")
	if ok || len(wrong) == 0 || !strings.Contains(strings.Join(wrong, "\n"), "wrong answer") {
		t.Fatalf("goTest = %v, %q; want a failure naming the wrong answer", ok, wrong)
	}
}

type unavailableExecutor struct{ calls int }

func (e *unavailableExecutor) Execute(context.Context, sandbox.Payload) (sandbox.Result, error) {
	e.calls++
	return sandbox.Result{ExitCode: -1}, fmt.Errorf("%w: no jail", models.ErrSandboxUnavailable)
}

// No usable jail is an error, never a host run.
func TestGoTestInFailsClosedWithoutTheJail(t *testing.T) {
	executor := &unavailableExecutor{}
	ok, _, err := goTestIn(executor, t.TempDir(), "./...")
	if ok || !errors.Is(err, models.ErrSandboxUnavailable) || executor.calls != 1 {
		t.Fatalf("goTestIn = %v, %v after %d calls; want ErrSandboxUnavailable and no retry", ok, err, executor.calls)
	}
}
