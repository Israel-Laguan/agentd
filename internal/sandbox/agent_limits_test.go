package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// T-081: an ACP agent runs with an address-space and a CPU-time limit, as hard
// limits the agent cannot raise.
func TestAgentCommandAppliesTheDefaultAgentLimits(t *testing.T) {
	requireJail(t)
	executor, workspace := testExecutor(t, nil)
	executor.Egress = &Egress{Home: t.TempDir()}
	limits := agentProcLimits(t, executor, workspace)
	for _, want := range []string{
		"Max address space 4294967296 4294967296 bytes",
		"Max cpu time 600 600 seconds",
	} {
		if !strings.Contains(limits, want) {
			t.Errorf("agent limits lack %q:\n%s", want, limits)
		}
	}
}

// A configured agent limit replaces the default.
func TestAgentCommandAppliesConfiguredAgentLimits(t *testing.T) {
	requireJail(t)
	executor, workspace := testExecutor(t, nil)
	executor.Egress = &Egress{Home: t.TempDir()}
	executor.AgentLimits = ResourceLimits{AddressSpaceBytes: 1 << 30, CPUSeconds: 30}
	limits := agentProcLimits(t, executor, workspace)
	for _, want := range []string{"Max address space 1073741824 1073741824 bytes", "Max cpu time 30 30 seconds"} {
		if !strings.Contains(limits, want) {
			t.Errorf("agent limits lack %q:\n%s", want, limits)
		}
	}
}

// The limit holds: an agent that allocates past its address space fails.
func TestAgentCommandEnforcesTheAddressSpaceLimit(t *testing.T) {
	requireJail(t)
	executor, workspace := testExecutor(t, nil)
	executor.Egress = &Egress{Home: t.TempDir()}
	executor.AgentLimits = ResourceLimits{AddressSpaceBytes: 64 << 20}
	cmd, err := executor.AgentCommand(context.Background(), workspace,
		[]string{"bash", "-c", `x=$(head -c 134217728 /dev/zero | tr '\0' a); echo "allocated ${#x}"`}, false)
	if err != nil {
		t.Fatalf("AgentCommand: %v", err)
	}
	if out, err := cmd.Output(); err == nil || strings.Contains(string(out), "allocated 134217728") {
		t.Fatalf("agent held 128 MiB under a 64 MiB limit: out = %q, err = %v", out, err)
	}
}

// A Node agent starts and works under the default limits. Node 24 does not
// start at all under a 1 GiB address space, so the default leaves headroom.
func TestAgentCommandRunsNodeUnderTheDefaultLimits(t *testing.T) {
	requireJail(t)
	executor, workspace := testExecutor(t, nil)
	executor.Egress = &Egress{Home: t.TempDir()}
	executor.ToolchainPaths = []string{nodeToolchain(t)}
	script := `let s = ""; for (let i = 0; i < 500; i++) s = JSON.stringify({i, p: "x".repeat(32768)}).slice(0, 8); console.log("node ok " + s)`
	cmd, err := executor.AgentCommand(context.Background(), workspace, []string{"node", "-e", script}, false)
	if err != nil {
		t.Fatalf("AgentCommand: %v", err)
	}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "node ok") {
		t.Fatalf("node under the agent limits: out = %q, err = %v", out, err)
	}
}

// A limit the shell cannot set stops the agent before it starts.
func TestAgentLimitScriptFailsClosed(t *testing.T) {
	script := fmt.Sprintf(agentLimitScript, 4<<20, 600) + "echo started"
	// Both inherited limits at 1 GiB, below the 4 GiB the script asks for; a
	// failed setup exits 99, never the 125 under test.
	out, err := exec.Command("bash", "-c", "ulimit -v 1048576 || exit 99; "+script).CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 125 || strings.Contains(string(out), "started") {
		t.Fatalf("out = %q, err = %v; want exit 125 and no start", out, err)
	}
}

// agentProcLimits starts an agent that prints its /proc/self/limits, with
// runs of spaces squeezed to one.
func agentProcLimits(t *testing.T, executor *BashExecutor, workspace string) string {
	t.Helper()
	cmd, err := executor.AgentCommand(context.Background(), workspace, []string{"cat", "/proc/self/limits"}, false)
	if err != nil {
		t.Fatalf("AgentCommand: %v", err)
	}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("agent: %v", err)
	}
	return strings.Join(strings.Fields(strings.ReplaceAll(string(out), "\n", " | ")), " ")
}

// nodeToolchain is the directory holding node's bin/, or a skip.
func nodeToolchain(t *testing.T) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH")
	}
	resolved, err := filepath.EvalSymlinks(node)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(filepath.Dir(resolved))
}
