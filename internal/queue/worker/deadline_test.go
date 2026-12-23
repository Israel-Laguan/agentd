package worker

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/models"
	"agentd/internal/testutil"
)

// ctxWriteStore fails writes on a done context, as the SQLite store does.
type ctxWriteStore struct{ *testutil.FakeKanbanStore }

func (s ctxWriteStore) IncrementRetryCount(ctx context.Context, id string, at time.Time) (*models.Task, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.FakeKanbanStore.IncrementRetryCount(ctx, id, at)
}

func (s ctxWriteStore) UpdateTaskState(ctx context.Context, id string, at time.Time, next models.TaskState) (*models.Task, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.FakeKanbanStore.UpdateTaskState(ctx, id, at, next)
}

func (s ctxWriteStore) UpdateTaskResult(ctx context.Context, id string, at time.Time, result models.TaskResult) (*models.Task, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.FakeKanbanStore.UpdateTaskResult(ctx, id, at, result)
}

// B-126: an attempt that hits the task deadline is a failed attempt. Its
// writes ran on the expired context, so the task stayed RUNNING, uncounted,
// and was run again forever.
func TestAnAttemptThatHitsTheDeadlineIsCounted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		maxRetries int
		cancel     bool // the run is cancelled (daemon stop, human comment) before its deadline
		want       models.TaskState
		wantCount  int
	}{
		{"retries left", 3, false, models.TaskStateReady, 1},
		{"budget spent", 1, false, models.TaskStateFailedRequiresHuman, 1},
		{"cancelled, not expired", 3, true, models.TaskStateRunning, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store, task, project, profile := acpTask(t, fakeagent.Script(fakeagent.Step{SleepMS: 60_000}), "hang", false)
			rt, _, _ := acpRuntime(t)
			w := NewWorker(ctxWriteStore{store}, nil, &routingTestSandbox{}, nil, &mockEventSink{},
				WorkerOptions{Routes: acpRoutes(), ACP: rt, MaxRetries: tc.maxRetries})
			timeout := 500 * time.Millisecond
			if tc.cancel {
				timeout = time.Minute
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			if tc.cancel {
				time.AfterFunc(500*time.Millisecond, cancel)
			}
			w.dispatchProcess(ctx, task, project, profile)
			got, err := store.GetTask(context.Background(), task.ID)
			if err != nil || got.State != tc.want || got.RetryCount != tc.wantCount {
				t.Fatalf("task = %s with %d retries, %v; want %s with %d", got.State, got.RetryCount, err, tc.want, tc.wantCount)
			}
		})
	}
}

// A step before the agent's call can hit the deadline too, and fails the task.
func TestFailHardAfterTheDeadlineReachesTheBoard(t *testing.T) {
	t.Parallel()
	store, task, _, _ := acpTask(t, "work", "do the thing", false)
	w := NewWorker(ctxWriteStore{store}, nil, &routingTestSandbox{}, nil, &mockEventSink{}, WorkerOptions{})
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	w.FailHard(ctx, task, context.DeadlineExceeded)
	got, err := store.GetTask(context.Background(), task.ID)
	if err != nil || got.State != models.TaskStateFailed {
		t.Fatalf("task = %+v, %v; want FAILED", got, err)
	}
}

// The time a late failure gets is one budget, however many steps ask for it, and
// a step that uses up its part leaves some for the write that follows.
func TestTheTimeAfterTheDeadlineIsNotRenewed(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		defer cancel()
		start := time.Now()
		first, stop := pastDeadline(ctx)
		defer stop()
		<-first.Done() // a split's model call that never answers
		last, stop := pastDeadline(first)
		defer stop()
		if last.Err() != nil {
			t.Fatal("no time left to record the failure")
		}
		<-last.Done()
		if spent := time.Since(start); spent != 15*time.Second {
			t.Fatalf("spent %s after the deadline, want 15s", spent)
		}
		for name, renew := range map[string]func(context.Context) (context.Context, context.CancelFunc){"pastDeadline": pastDeadline, "liveContext": liveContext} {
			again, stop := renew(last)
			defer stop()
			if again.Err() == nil {
				t.Errorf("%s renewed a spent budget", name)
			}
		}
	})
}
