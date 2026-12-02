package worker

import (
	"context"
	"testing"

	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/models"
)

type refusingBudgetTracker struct{ reserves int }

func (b *refusingBudgetTracker) Reserve(string) error {
	b.reserves++
	return models.ErrBudgetExceeded
}
func (b *refusingBudgetTracker) Add(string, int)  {}
func (b *refusingBudgetTracker) Usage(string) int { return 0 }
func (b *refusingBudgetTracker) Reset(string)     {}

// An ACP exec.turn reserves the task token budget before the agent starts.
func TestACPExecutionReservesTaskBudget(t *testing.T) {
	t.Parallel()
	script := fakeagent.Script(report(map[string]any{"summary": "summary"}))
	w, store, task, project, profile, sink, _ := acpFixture(t, script, false)
	tracker := &refusingBudgetTracker{}
	w.budgetTracker = tracker

	w.dispatchProcess(context.Background(), task, project, profile)

	if tracker.reserves == 0 {
		t.Fatal("task budget was never reserved for the ACP call")
	}
	got, err := store.GetTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got.State == models.TaskStateCompleted {
		t.Fatal("task completed despite an exhausted task token budget")
	}
	if recs := sink.all(); len(recs) != 0 {
		t.Fatalf("acp call records = %+v, want none: the agent must not start over budget", recs)
	}
}
