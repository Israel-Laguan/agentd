package worker

import (
	"context"
	"testing"

	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/models"
	"agentd/internal/stage"
)

// TestExecutionResultTakesPlainText: cline reports prose as the result, and
// refusing it made the agent repeat the report until it gave up (B-116).
func TestExecutionResultTakesPlainText(t *testing.T) {
	contract := stage.NewContract[acpExecution]()
	for raw, want := range map[string]string{
		`"Added CountLines and tests"`:             `{"summary":"Added CountLines and tests"}`,
		`{"summary":"Added CountLines and tests"}`: `{"summary":"Added CountLines and tests"}`,
		`"  "`: "", `{}`: "", `3`: "",
	} {
		got, err := contract.Check([]byte(raw))
		if string(got) != want || (err == nil) != (want != "") {
			t.Errorf("Check(%s) = %s, %v; want %q", raw, got, err, want)
		}
	}
}

// B-129: the tool's schema marks result optional, and an execution result holds
// only a summary, so a completed report with just its summary is complete.
func TestExecutionReportedWithOnlyASummaryCompletes(t *testing.T) {
	t.Parallel()
	for summary, want := range map[string]models.TaskState{
		"Fixed Add":  models.TaskStateCompleted,
		"[ok] fixed": models.TaskStateCompleted,
		" ":          models.TaskStateReady, // refused: no outcome, so the attempt is retried
	} {
		script := fakeagent.Script(fakeagent.Step{Tool: &fakeagent.Tool{Name: "report_outcome", Args: map[string]any{"outcome": "completed", "summary": summary}}})
		w, store, task, project, profile, _, _ := acpFixture(t, script, false)
		w.maxRetries = 3
		w.dispatchProcess(context.Background(), task, project, profile)
		if got, err := store.GetTask(context.Background(), task.ID); err != nil || got.State != want {
			t.Errorf("summary %q: task = %+v, %v; want %s", summary, got, err, want)
		}
	}
}
