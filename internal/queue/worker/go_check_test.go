package worker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentd/internal/models"
	"agentd/internal/sandbox"
)

// goTest runs go test in dir inside the bubblewrap jail (B-106): the code
// under test is agent-written, so it gets no network, a read-only workspace,
// a read-only Go toolchain and only the jail's tmpfs to write to. Module
// downloads and toolchain switches are off, so the check is offline. There is
// no host fallback: an unusable jail fails the test (or skips it off CI).
func goTest(t *testing.T, dir string, args ...string) (bool, []string) {
	t.Helper()
	ok, wrong, err := goTestIn(goCheckExecutor(t, dir), dir, args...)
	requireGoCheckJail(t, dir, err)
	return ok, wrong
}

// goTestOutput is goTest for a caller that reads go test's own output.
func goTestOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	result, err := runGoTest(goCheckExecutor(t, dir), dir, args...)
	requireGoCheckJail(t, dir, err)
	return result.Stdout + "\n" + result.Stderr
}

func goCheckExecutor(t *testing.T, dir string) *sandbox.BashExecutor {
	t.Helper()
	goroot, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatalf("go env GOROOT: %v", err)
	}
	return &sandbox.BashExecutor{
		Root:           filepath.Dir(dir),
		Backend:        sandbox.BackendBubblewrap,
		ToolchainPaths: []string{strings.TrimSpace(string(goroot))},
		Inactivity:     10 * time.Minute, // a cold build cache prints nothing for a while
	}
}

func requireGoCheckJail(t *testing.T, dir string, err error) {
	t.Helper()
	if errors.Is(err, models.ErrSandboxUnavailable) && os.Getenv("CI") == "" {
		t.Skipf("go check needs the bubblewrap jail: %v", err)
	}
	if err != nil {
		t.Fatalf("jailed go test in %s: %v", dir, err)
	}
}

// goTestIn runs go test through executor and returns its failure lines (test
// errors and build errors). An executor error is returned, never retried
// unjailed.
func goTestIn(executor sandbox.Executor, dir string, args ...string) (bool, []string, error) {
	result, err := runGoTest(executor, dir, args...)
	if err != nil {
		return false, nil, err
	}
	var wrong []string
	for _, line := range strings.Split(result.Stdout+"\n"+result.Stderr, "\n") {
		if line = strings.TrimSpace(line); strings.Contains(line, ".go:") {
			wrong = append(wrong, line)
		}
	}
	return result.ExitCode == 0, wrong, nil
}

func runGoTest(executor sandbox.Executor, dir string, args ...string) (sandbox.Result, error) {
	return executor.Execute(context.Background(), sandbox.Payload{
		WorkspacePath:     dir,
		Command:           strings.Join(append([]string{"go", "test", "-count=1"}, args...), " "),
		ReadOnlyWorkspace: true,
		EnvVars: []string{
			"GOCACHE=/tmp/go-cache", "GOTMPDIR=/tmp", "TMPDIR=/tmp", "GOPATH=/tmp/go-path",
			"GOPROXY=off", "GOFLAGS=-mod=mod", "GOTOOLCHAIN=local", "GOTELEMETRY=off", "CGO_ENABLED=0",
		},
	})
}
