package worker

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"agentd/internal/models"
	"agentd/internal/sandbox"
)

var errNoJail = fmt.Errorf("%w: bwrap is not installed", models.ErrSandboxUnavailable)

func noJailStart([]string, string, string) (ACPRun, error) { return ACPRun{}, errNoJail }

// noJailSandbox refuses every command, as an explicit bubblewrap with no
// usable jail does.
type noJailSandbox struct{ calls int }

func (s *noJailSandbox) Execute(context.Context, sandbox.Payload) (sandbox.Result, error) {
	s.calls++
	return sandbox.Result{ExitCode: -1}, errNoJail
}

// B-142: no retry can fix a missing jail, so the task ends at once, with the
// reason on it and its retry budget untouched.
func TestAnUnusableJailEndsTheTaskWithoutARetry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("run start", func(t *testing.T) {
		t.Parallel()
		w, store, task, project, profile, _, _ := acpFixture(t, "work", false)
		w.acp.Start = noJailStart
		w.dispatchProcess(ctx, task, project, profile)
		requireFailedByJail(t, store, task.ID)
	})
	t.Run("agent command", func(t *testing.T) {
		t.Parallel()
		w, store, task, project, profile, _, _ := acpFixture(t, "work", false)
		w.acp.Start = func([]string, string, string) (ACPRun, error) {
			return ACPRun{Home: t.TempDir(), Close: func() {}, Command: func(context.Context, string, []string, bool) (*exec.Cmd, error) {
				return nil, errNoJail
			}}, nil
		}
		w.dispatchProcess(ctx, task, project, profile)
		requireFailedByJail(t, store, task.ID)
	})
	t.Run("golden check", func(t *testing.T) {
		t.Parallel()
		store, task, _, _ := acpDraftTask(t, models.DraftTask{Title: "work", SuccessCriteria: []string{"one", "two"},
			GoldenCriteria: []models.GoldenCriterion{{Criterion: "one", CheckCommand: "true"}, {Criterion: "two", CheckCommand: "true"}}})
		box := &noJailSandbox{}
		w := NewWorker(store, nil, box, nil, &mockEventSink{}, WorkerOptions{})
		if w.checkGoldenCriteria(ctx, task) {
			t.Fatal("golden checks passed with no jail to run them in")
		}
		requireFailedByJail(t, store, task.ID)
		if box.calls != 1 {
			t.Errorf("ran %d checks, want 1: the jail does not come back between two checks", box.calls)
		}
		events, err := store.ListEventsByTask(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got := lastGoldenCycle(events); got.Cycle != 0 {
			t.Errorf("golden cycle = %+v, want none: the agent's work was not judged", got)
		}
	})
}

func requireFailedByJail(t *testing.T, store models.KanbanStore, taskID string) {
	t.Helper()
	got, err := store.GetTask(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != models.TaskStateFailed || got.RetryCount != 0 {
		t.Fatalf("task = %s with %d retries, want FAILED with 0", got.State, got.RetryCount)
	}
	events, err := store.ListEventsByTask(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Type == models.EventTypeResult && strings.Contains(e.Payload, "bwrap is not installed") {
			return
		}
	}
	t.Error("the task's result does not give the reason")
}
