package kanban

import (
	"context"
	"testing"
	"time"

	"agentd/internal/models"
)

type spyCanceller struct {
	calls []string
	run   int
}

func (s *spyCanceller) Cancel(taskID string, runID int) bool {
	s.calls, s.run = append(s.calls, taskID), runID
	return true
}

func TestAddComment_HumanAuthorTriggersCanceller(t *testing.T) {
	store := newTestStore(t)
	spy := &spyCanceller{}
	store = store.WithCanceller(spy)

	parent := seedTestTask(t, store, "cancel-target", models.TaskStateRunning)

	err := store.AddComment(context.Background(), models.Comment{
		TaskID: parent.ID,
		Author: "Human",
		Body:   "stop please",
	})
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	if len(spy.calls) != 1 || spy.calls[0] != parent.ID {
		t.Fatalf("Cancel calls = %v, want [%s]", spy.calls, parent.ID)
	}

	task, err := store.GetTask(context.Background(), parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.State != models.TaskStateInConsideration {
		t.Fatalf("state = %s, want IN_CONSIDERATION", task.State)
	}
}

func TestAddComment_SystemAuthorDoesNotTriggerCanceller(t *testing.T) {
	store := newTestStore(t)
	spy := &spyCanceller{}
	store = store.WithCanceller(spy)

	parent := seedTestTask(t, store, "system-comment", models.TaskStateRunning)

	err := store.AddComment(context.Background(), models.Comment{
		TaskID: parent.ID,
		Author: "System",
		Body:   "internal note",
	})
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	if len(spy.calls) != 0 {
		t.Fatalf("Cancel calls = %v, want none", spy.calls)
	}
}

func TestAddComment_NilCancellerDoesNotPanic(t *testing.T) {
	store := newTestStore(t)
	parent := seedTestTask(t, store, "nil-canceller", models.TaskStateRunning)

	err := store.AddComment(context.Background(), models.Comment{
		TaskID: parent.ID,
		Author: "Human",
		Body:   "should not panic",
	})
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
}

// B-138: each claim is a new run, and a comment stops the run it found.
func TestAClaimNumbersTheRunACommentStops(t *testing.T) {
	ctx := context.Background()
	spy := &spyCanceller{}
	store := newTestStore(t).WithCanceller(spy)
	id := seedTestTask(t, store, "runs", models.TaskStateReady).ID
	for want := 1; want <= 2; want++ {
		claimed, err := store.ClaimNextReadyTasks(ctx, 1)
		if err != nil || len(claimed) != 1 {
			t.Fatalf("claim = %v, %v", claimed, err)
		}
		running, err := store.MarkTaskRunning(ctx, id, claimed[0].UpdatedAt, 1)
		if err != nil {
			t.Fatal(err)
		}
		if claimed[0].RunID != want || running.RunID != want {
			t.Fatalf("run = %d claimed, %d running, want %d", claimed[0].RunID, running.RunID, want)
		}
		if want == 1 {
			if _, err := store.UpdateTaskState(ctx, id, running.UpdatedAt, models.TaskStateReady); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := store.AddComment(ctx, models.Comment{TaskID: id, Author: "Human", Body: "stop"}); err != nil {
		t.Fatal(err)
	}
	if spy.run != 2 {
		t.Fatalf("the comment stopped run %d, want 2", spy.run)
	}
}

// B-138: the row a run starts with is its own, however fast it is stopped and
// claimed again; with the next run's row it could write over that run.
func TestMarkTaskRunningReturnsItsOwnRun(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	id := seedTestTask(t, store, "own-run", models.TaskStateReady).ID
	next := make(chan *models.Task)
	for range 100 {
		claimed, err := store.ClaimNextReadyTasks(ctx, 1)
		if err != nil || len(claimed) != 1 {
			t.Fatalf("claim = %v, %v", claimed, err)
		}
		go func() { // the run is stopped as soon as it is RUNNING, and the next one starts
			for {
				row, err := store.GetTask(ctx, id)
				if err != nil || row.State != models.TaskStateRunning {
					continue
				}
				_, _ = store.UpdateTaskState(ctx, id, row.UpdatedAt, models.TaskStateReady)
				if again, err := store.ClaimNextReadyTasks(ctx, 1); err == nil && len(again) == 1 {
					row, _ = store.MarkTaskRunning(ctx, id, again[0].UpdatedAt, 1)
				}
				next <- row
				return
			}
		}()
		running, err := store.MarkTaskRunning(ctx, id, claimed[0].UpdatedAt, 1)
		later := <-next
		if err != nil {
			t.Fatal(err)
		}
		if running.State != models.TaskStateRunning || running.RunID != claimed[0].RunID {
			t.Fatalf("MarkTaskRunning returned run %d %s, want run %d RUNNING", running.RunID, running.State, claimed[0].RunID)
		}
		if later == nil || later.RunID != claimed[0].RunID+1 {
			t.Fatalf("the next run = %+v, want run %d", later, claimed[0].RunID+1)
		}
		if _, err := store.UpdateTaskState(ctx, id, later.UpdatedAt, models.TaskStateReady); err != nil {
			t.Fatal(err)
		}
	}
}

// A run that waited for the write lock starts its heartbeat when it gets it, or
// the stale sweep could take a run that has just begun.
func TestMarkTaskRunningStampsTheTimeItWrites(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	seedTestTask(t, store, "stamp", models.TaskStateReady)
	claimed, err := store.ClaimNextReadyTasks(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := beginImmediate(ctx, store.db)
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan time.Time, 1)
	time.AfterFunc(100*time.Millisecond, func() {
		released <- utcNow()
		_ = tx.Rollback()
	})
	running, err := store.MarkTaskRunning(ctx, claimed[0].ID, claimed[0].UpdatedAt, 1)
	if err != nil {
		t.Fatal(err)
	}
	if free := <-released; running.LastHeartbeat.Before(free) {
		t.Fatalf("heartbeat = %s, before the lock was free at %s", running.LastHeartbeat, free)
	}
}
