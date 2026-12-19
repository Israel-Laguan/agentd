//go:build !windows

package sandbox

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestConfigureProcessSetsProcessGroup(t *testing.T) {
	cmd := exec.Command("bash", "-c", "echo ok")
	configureProcess(cmd, ResourceLimits{})
	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr = nil")
	}
	if !cmd.SysProcAttr.Setpgid {
		t.Fatal("Setpgid = false")
	}
}

func TestWithResourceLimitsWrapsCommandWithUlimit(t *testing.T) {
	command := withResourceLimits("echo ok", ResourceLimits{
		AddressSpaceBytes: 2048 * 1024,
		CPUSeconds:        10,
		OpenFiles:         128,
		Processes:         64,
	}, true)
	for _, expected := range []string{"ulimit -Sv 2048", "ulimit -t 10", "ulimit -n 128", "ulimit -u 64", "echo ok"} {
		if !strings.Contains(command, expected) {
			t.Fatalf("command = %q, missing %q", command, expected)
		}
	}
}

// The limits apply to the command itself, not to a subshell that exits first.
func TestWithResourceLimitsAppliesToTheCommand(t *testing.T) {
	limits := ResourceLimits{AddressSpaceBytes: 1 << 30, CPUSeconds: 10, OpenFiles: 128, Processes: 64}
	out, err := exec.Command("bash", "-c", withResourceLimits("ulimit -Sv; ulimit -t; ulimit -n", limits, false)).Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(out)); strings.Join(got, " ") != "1048576 10 128" {
		t.Fatalf("limits in the command = %q, want 1048576 10 128", got)
	}
}

// Off the jail the process limit is left alone: it would count the host
// user's every thread and fail the command's forks.
// A limit the shell cannot set is skipped even under errexit (SHELLOPTS can
// arrive through sandbox.extra_env): the command still runs.
func TestWithResourceLimitsSkipsAnUnsettableLimitUnderErrexit(t *testing.T) {
	limits := ResourceLimits{AddressSpaceBytes: 1 << 30, CPUSeconds: 10, OpenFiles: 128, Processes: 64}
	cmd := exec.Command("bash", "-c", "ulimit -t 1 && exec bash -c \"$0\"", withResourceLimits("echo ran", limits, true))
	cmd.Env = append(os.Environ(), "SHELLOPTS=errexit")
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "ran") {
		t.Fatalf("out = %q, err = %v; want the command to run", out, err)
	}
}

func TestWithResourceLimitsSetsProcessesOnlyInTheJail(t *testing.T) {
	limits := ResourceLimits{Processes: 64}
	if strings.Contains(withResourceLimits("true", limits, false), "ulimit -u") {
		t.Fatal("filter-only command sets ulimit -u")
	}
	if !strings.Contains(withResourceLimits("true", limits, true), "ulimit -u 64") {
		t.Fatal("jailed command lacks ulimit -u 64")
	}
}

// A jailed command runs under every configured limit, and can still fork.
func TestJailedCommandRunsUnderItsLimits(t *testing.T) {
	requireJail(t)
	executor, workspace := testExecutor(t, nil)
	executor.Backend = BackendBubblewrap
	executor.Limits = ResourceLimits{AddressSpaceBytes: 1 << 30, CPUSeconds: 10, OpenFiles: 128, Processes: 64}
	result, err := executor.Execute(context.Background(), testPayload(workspace, "echo $(ulimit -Sv) $(ulimit -t) $(ulimit -n) $(ulimit -u)"))
	if err != nil || strings.Join(strings.Fields(result.Stdout), " ") != "1048576 10 128 64" {
		t.Fatalf("limits = %q, %v; want 1048576 10 128 64", result.Stdout, err)
	}
}
