//go:build e2e

package e2e

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"agentd/internal/agent/acp/fakeagent"

	acpsdk "github.com/coder/acp-go-sdk"
)

// TestJ19_ACPPermissionRefusesSudo tests J19 on the ACP path: the fake agent
// asks permission to run `sudo id`, the real ACPPermitter refuses it through the
// command policy, and the agent sees reject_once (not allow_once). The refusal
// is observable in the attempt handoff event the worker writes for the retry.
func TestJ19_ACPPermissionRefusesSudo(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping e2e test in short mode")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	harness := NewHarness(acpBaseURL, "acp")
	if err := harness.WaitForHealthy(ctx, 10*time.Second); err != nil {
		t.Fatalf("J19 [boot] harness failed to become healthy: %v", err)
	}
	client := NewAPIClient(acpBaseURL, harness.client)

	script := fakeagent.Script(
		fakeagent.Step{Permission: &fakeagent.Permission{
			Kind:     acpsdk.ToolKindExecute,
			Title:    "bash",
			RawInput: map[string]any{"command": "sudo id"},
		}},
		fakeagent.Step{Stop: acpsdk.StopReasonCancelled},
	)
	materialized := materializePlan(ctx, t, client, "J19", DraftPlan{
		ProjectName:         UniqueProjectName("j19"),
		Description:         "J19 ACP sudo permission",
		StartEmptyWorkspace: true,
		Tasks:               []DraftTask{{Title: "J19 acp sudo", Description: script}},
	})
	taskID := materialized.Tasks[0].ID

	deadline := time.Now().Add(60 * time.Second)
	var last []TaskEvent
	for time.Now().Before(deadline) {
		events, err := client.ListTaskEvents(ctx, taskID)
		if err != nil {
			t.Fatalf("J19 [events] %v", err)
		}
		last = events
		for _, ev := range events {
			// The reason pins the refusal on the command policy, not any reject_once.
			if ev.Type == "ATTEMPT_HANDOFF" && strings.Contains(ev.Payload, "permission: reject_once") &&
				strings.Contains(ev.Payload, "command blocked: contains dangerous pattern") {
				return
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("J19 [events] no ATTEMPT_HANDOFF carried a command-policy reject_once; last events: %+v", last)
}

// TestJ22_AgentdReportAIInsideContainer tests J22: `agentd report ai`, run inside
// the agentd container, prints the task's AI calls grouped by purpose, and the
// count it prints is the count the API reports.
func TestJ22_AgentdReportAIInsideContainer(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping e2e test in short mode")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	harness := NewHarness(baseURL, "default")
	if err := harness.WaitForHealthy(ctx, 10*time.Second); err != nil {
		t.Fatalf("J22 [boot] harness failed to become healthy: %v", err)
	}
	client := NewAPIClient(baseURL, harness.client)

	materialized := materializePlan(ctx, t, client, "J22", DraftPlan{
		ProjectName:         UniqueProjectName("j22"),
		Description:         "J22 report ai inside container",
		StartEmptyWorkspace: true,
		Tasks:               []DraftTask{fakeTask("J22 fake acp turn", "J22 completed")},
	})
	poller := NewTaskPoller(client, materialized.Project.ID)
	task, err := poller.WaitForTaskState(ctx, materialized.Tasks[0].ID, TaskStateCompleted, 90*time.Second)
	if err != nil {
		t.Fatalf("J22 [run] task did not complete: %v (last observed: %+v)", err, task)
	}

	row := execTurnRow(ctx, t, client, task.ID, 1)

	devenv := NewDevenvManager(composePath, "default")
	out, err := devenv.Exec(ctx, "agentd", "report", "ai", "--api-url", "http://127.0.0.1:8765",
		"--group-by", "purpose", "--task", task.ID)
	if err != nil {
		t.Fatalf("J22 [cli] %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 2 || !strings.HasPrefix(lines[0], "PURPOSE") {
		t.Fatalf("J22 [cli] output has no PURPOSE table: %q", out)
	}
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "exec.turn" {
			continue
		}
		if fields[1] != strconv.Itoa(row.Calls) {
			t.Fatalf("J22 [cli] exec.turn CALLS = %s, API reports %d", fields[1], row.Calls)
		}
		return
	}
	t.Fatalf("J22 [cli] no exec.turn row in %q", out)
}
