package worker

import (
	"context"
	"errors"
	"testing"

	"agentd/internal/models"
	"agentd/internal/testutil"
)

// runningTask materializes one task and starts it, returning the RUNNING row
// the way a worker holds it when it decides to requeue.
func runningTask(t *testing.T, store *testutil.FakeKanbanStore) models.Task {
	t.Helper()
	ctx := context.Background()
	_, tasks, err := store.MaterializePlan(ctx, models.DraftPlan{
		ProjectName: "requeue",
		Tasks:       []models.DraftTask{{Title: "t", Description: "d"}},
	})
	if err != nil || len(tasks) != 1 {
		t.Fatalf("MaterializePlan() = (%d tasks, %v)", len(tasks), err)
	}
	running, err := store.MarkTaskRunning(ctx, tasks[0].ID, tasks[0].UpdatedAt, 1)
	if err != nil {
		t.Fatalf("MarkTaskRunning() error = %v", err)
	}
	return *running
}

func stateOf(t *testing.T, store models.KanbanStore, id string) models.TaskState {
	t.Helper()
	task, err := store.GetTask(context.Background(), id)
	if err != nil {
		t.Fatalf("GetTask() error = %v", err)
	}
	return task.State
}

// B-018: a requeue whose version loses the race to another writer used to be
// dropped, leaving the task QUEUED/RUNNING until the reconciler's age
// threshold. The fake stores ignore the version, so this needs the contended
// store to be visible at all.
func TestRequeueTaskRetriesAfterLostOptimisticLock(t *testing.T) {
	t.Parallel()
	fake := testutil.NewFakeStore()
	running := runningTask(t, fake)
	store := testutil.NewContendedStateStore(fake, 1)

	if _, err := RequeueTask(context.Background(), store, running, models.TaskStateRunning); err != nil {
		t.Fatalf("RequeueTask() error = %v", err)
	}
	if got := stateOf(t, fake, running.ID); got != models.TaskStateReady {
		t.Fatalf("state = %s, want READY: the requeue was dropped", got)
	}
	if got := store.StateUpdateAttempts(); got != 2 {
		t.Fatalf("UpdateTaskState attempts = %d, want 2 (one lost, one retried)", got)
	}
}

func TestWorkerRequeueSurvivesLostOptimisticLock(t *testing.T) {
	t.Parallel()
	fake := testutil.NewFakeStore()
	running := runningTask(t, fake)
	w := NewWorker(testutil.NewContendedStateStore(fake, 1), nil, nil, nil, nil, WorkerOptions{})

	w.requeue(context.Background(), running, "")

	if got := stateOf(t, fake, running.ID); got != models.TaskStateReady {
		t.Fatalf("state = %s, want READY", got)
	}
}

func TestRequeueTaskLeavesARowAnotherWriterMoved(t *testing.T) {
	t.Parallel()
	fake := testutil.NewFakeStore()
	running := runningTask(t, fake)
	if _, err := fake.UpdateTaskState(context.Background(), running.ID, running.UpdatedAt, models.TaskStateCompleted); err != nil {
		t.Fatalf("complete: %v", err)
	}
	store := testutil.NewContendedStateStore(fake, 0)

	// running carries the pre-completion version, so the write loses the lock.
	if _, err := RequeueTask(context.Background(), store, running, models.TaskStateRunning); err != nil {
		t.Fatalf("RequeueTask() error = %v, want nil: the row is no longer ours", err)
	}
	if got := stateOf(t, fake, running.ID); got != models.TaskStateCompleted {
		t.Fatalf("state = %s, want COMPLETED left alone", got)
	}
	if got := store.StateUpdateAttempts(); got != 1 {
		t.Fatalf("attempts = %d, want 1: a moved row must not be retried", got)
	}
}

func TestRequeueTaskStopsChasingAHotRow(t *testing.T) {
	t.Parallel()
	fake := testutil.NewFakeStore()
	running := runningTask(t, fake)
	store := testutil.NewContendedStateStore(fake, 1000)

	_, err := RequeueTask(context.Background(), store, running, models.TaskStateRunning)
	if !errors.Is(err, models.ErrOptimisticLock) {
		t.Fatalf("RequeueTask() error = %v, want ErrOptimisticLock once the bound is hit", err)
	}
	// A literal, not requeueAttempts: the point is that the bound does not drift.
	if got := store.StateUpdateAttempts(); got != 3 {
		t.Fatalf("attempts = %d, want exactly 3", got)
	}
}

// nextRun stops task's run and starts its next one, as a person's move to READY
// and a dispatch do.
func nextRun(t *testing.T, store *testutil.FakeKanbanStore, task models.Task) {
	t.Helper()
	ctx := context.Background()
	if _, err := store.UpdateTaskState(ctx, task.ID, task.UpdatedAt, models.TaskStateReady); err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimNextReadyTasks(ctx, 1)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim = %v, %v", claimed, err)
	}
	if _, err := store.MarkTaskRunning(ctx, task.ID, claimed[0].UpdatedAt, 1); err != nil {
		t.Fatal(err)
	}
}

// B-138: a run that was stopped may still settle its task. Each of its writes
// that looks at the row again finds the next run there and must leave it alone.
func TestAStoppedRunLeavesTheNextRunAlone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, settle := range map[string]func(*Worker, models.Task){
		"requeue":        func(w *Worker, old models.Task) { w.requeue(ctx, old, "golden checks failed") },
		"review handoff": func(w *Worker, old models.Task) { w.createReviewHandoff(ctx, old, "draft") },
		"re-block":       func(w *Worker, old models.Task) { _, _ = w.reblockTaskForPendingHITL(ctx, old) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := testutil.NewFakeStore()
			old := runningTask(t, fake)
			nextRun(t, fake, old)
			// The first write loses the lock, as the old run's version does in SQLite.
			w := NewWorker(testutil.NewContendedStateStore(fake, 1), nil, nil, nil, &mockEventSink{}, WorkerOptions{})
			settle(w, old)
			if got := mustGetTask(t, fake, old.ID); got.State != models.TaskStateRunning {
				t.Fatalf("task = %s, want the next run left RUNNING", got.State)
			}
		})
	}
}

// B-138: an old run that comes late to its start must not start an agent.
func TestAStoppedRunDoesNotStartItsAgent(t *testing.T) {
	t.Parallel()
	w, store, old, project, profile, _, log := acpFixture(t, "work", false)
	nextRun(t, store, old)
	w.dispatchProcess(context.Background(), old, project, profile)
	if starts, _ := log.runs(); len(starts) != 0 {
		t.Fatalf("agent runs = %v, want none: the task's next run has it", starts)
	}
}
