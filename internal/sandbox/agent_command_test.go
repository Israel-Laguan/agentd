package sandbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentd/internal/models"
)

// An ACP agent's process runs in the egress jail with its stdin and stdout
// passed through, since the driver speaks ACP over them; HOME is the agent's
// per-run home and the working directory is the workspace.
func TestAgentCommandPipesStdioThroughTheJail(t *testing.T) {
	requireJail(t)
	exec, workspace := testExecutor(t, nil)
	home := t.TempDir()
	exec.Egress = &Egress{Home: home}
	cmd, err := exec.AgentCommand(context.Background(), workspace, []string{"bash", "-c", `read -r line; echo "$line in $HOME at $PWD"`}, false)
	if err != nil {
		t.Fatalf("AgentCommand: %v", err)
	}
	if filepath.Base(cmd.Path) != "bwrap" {
		t.Fatalf("agent runs %q; want it under bwrap", cmd.Path)
	}
	if cmd.Stdin != nil {
		t.Fatal("cmd.Stdin is set; the ACP driver's StdinPipe needs it nil")
	}
	cmd.Stdin = strings.NewReader("ping\n")
	out, err := cmd.Output()
	if want := "ping in " + home + " at " + workspace; err != nil || strings.TrimSpace(string(out)) != want {
		t.Fatalf("output = %q, err = %v; want %q", out, err, want)
	}
}

// A read-only stage's agent cannot write the workspace with its own tools.
func TestAgentCommandBindsAReadOnlyWorkspace(t *testing.T) {
	requireJail(t)
	exec, workspace := testExecutor(t, nil)
	exec.Egress = &Egress{Home: t.TempDir()}
	cmd, err := exec.AgentCommand(context.Background(), workspace, []string{"bash", "-c", "echo started && touch written"}, true)
	if err != nil {
		t.Fatalf("AgentCommand: %v", err)
	}
	var stdout strings.Builder
	cmd.Stdout = &stdout
	if err := cmd.Run(); err == nil {
		t.Fatal("the agent wrote in a read-only workspace")
	}
	if !strings.Contains(stdout.String(), "started") {
		t.Fatalf("the agent did not start: stdout = %q", stdout.String())
	}
	if _, err := os.Stat(filepath.Join(workspace, "written")); !os.IsNotExist(err) {
		t.Fatalf("stat written: %v; want no file", err)
	}
}

// A read-write stage's agent can write the workspace with its own tools.
func TestAgentCommandBindsAWritableWorkspace(t *testing.T) {
	requireJail(t)
	exec, workspace := testExecutor(t, nil)
	exec.Egress = &Egress{Home: t.TempDir()}
	cmd, err := exec.AgentCommand(context.Background(), workspace, []string{"bash", "-c", "touch written"}, false)
	if err != nil {
		t.Fatalf("AgentCommand: %v", err)
	}
	if err := cmd.Run(); err != nil {
		t.Fatalf("the agent could not write a writable workspace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "written")); err != nil {
		t.Fatalf("stat written: %v; want the file", err)
	}
}

// Egress binds its home after the workspace, so a home inside a read-only
// workspace would make it writable again.
func TestAgentCommandRefusesAnEgressHomeInsideAReadOnlyWorkspace(t *testing.T) {
	t.Parallel()
	exec, workspace := testExecutor(t, nil)
	home := filepath.Join(workspace, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	exec.Egress = &Egress{Home: home}
	if _, err := exec.AgentCommand(context.Background(), workspace, []string{"opencode", "acp"}, true); !errors.Is(err, models.ErrSandboxViolation) {
		t.Fatalf("err = %v; want ErrSandboxViolation", err)
	}
}

// A home that contains the workspace is writable at the workspace path too.
func TestAgentCommandRefusesAnEgressHomeContainingAReadOnlyWorkspace(t *testing.T) {
	t.Parallel()
	exec, workspace := testExecutor(t, nil)
	exec.Egress = &Egress{Home: filepath.Dir(workspace)}
	if _, err := exec.AgentCommand(context.Background(), workspace, []string{"opencode", "acp"}, true); !errors.Is(err, models.ErrSandboxViolation) {
		t.Fatalf("err = %v; want ErrSandboxViolation", err)
	}
}

// The agent never runs on the host: B-086 closed the host network and
// loopback, so with no usable jail, or no egress, the command is refused.
func TestAgentCommandIsRefusedOutsideTheJail(t *testing.T) {
	t.Parallel()
	exec, workspace := testExecutor(t, nil)
	exec.Backend = BackendFilterOnly
	exec.Egress = &Egress{}
	if _, err := exec.AgentCommand(context.Background(), workspace, []string{"opencode", "acp"}, false); !errors.Is(err, models.ErrSandboxUnavailable) {
		t.Fatalf("filter-only: err = %v; want ErrSandboxUnavailable", err)
	}
	exec.Backend, exec.Egress = BackendBubblewrap, nil
	if _, err := exec.AgentCommand(context.Background(), workspace, []string{"opencode", "acp"}, false); !errors.Is(err, models.ErrSandboxUnavailable) {
		t.Fatalf("no egress: err = %v; want ErrSandboxUnavailable", err)
	}
}

// A workspace symlink that points outside it is refused before the agent
// starts, as it is before a bash command runs (B-042).
func TestAgentCommandRefusesAnEscapingSymlink(t *testing.T) {
	t.Parallel()
	exec, workspace := testExecutor(t, nil)
	exec.Egress = &Egress{}
	if err := os.Symlink(t.TempDir(), filepath.Join(workspace, "outside")); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.AgentCommand(context.Background(), workspace, []string{"opencode", "acp"}, false); !errors.Is(err, models.ErrSandboxViolation) {
		t.Fatalf("err = %v; want ErrSandboxViolation", err)
	}
}

// Stopping an agent ends the commands it started too, not only the agent (B-135).
func TestAgentCommandEndsTheAgentsChildrenWhenCancelled(t *testing.T) {
	requireJail(t)
	exec, workspace := testExecutor(t, nil)
	exec.Egress = &Egress{Home: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd, err := exec.AgentCommand(ctx, workspace, []string{"bash", "-c", "setsid bash -c 'while :; do echo x >> ticks; sleep 0.02; done' & wait"}, false)
	if err != nil {
		t.Fatalf("AgentCommand: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	size := func() int64 {
		info, err := os.Stat(filepath.Join(workspace, "ticks"))
		if err != nil {
			return 0
		}
		return info.Size()
	}
	for deadline := time.Now().Add(10 * time.Second); size() == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the agent's child never ran")
		}
	}
	cancel()
	_ = cmd.Wait()
	time.Sleep(200 * time.Millisecond) // the kernel ends the jail's processes after its parent
	before := size()
	time.Sleep(300 * time.Millisecond)
	if after := size(); after != before {
		t.Fatalf("the agent's child still writes after the stop: %d then %d bytes", before, after)
	}
}
