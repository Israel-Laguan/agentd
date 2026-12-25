package kanban

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"agentd/internal/models"
)

func TestUpsertScheduledTaskPreservesLastFiredOnConflict(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()

	fired := time.Date(2026, 5, 21, 10, 0, 0, 0, time.UTC)
	entry := models.ScheduledTask{
		ID:          "health",
		CronExpr:    "*/5 * * * *",
		Title:       "Health",
		ContextFn:   "static",
		Kind:        models.ScheduledTaskKindDispatch,
		Enabled:     true,
		LastFiredAt: &fired,
	}
	if err := store.UpsertScheduledTask(ctx, entry); err != nil {
		t.Fatalf("initial upsert: %v", err)
	}

	// Bootstrap-style upsert without LastFiredAt must not clear persisted value.
	if err := store.UpsertScheduledTask(ctx, models.ScheduledTask{
		ID:        entry.ID,
		CronExpr:  entry.CronExpr,
		Title:     entry.Title,
		ContextFn: entry.ContextFn,
		Kind:      entry.Kind,
		Enabled:   entry.Enabled,
	}); err != nil {
		t.Fatalf("bootstrap upsert: %v", err)
	}

	tasks, err := store.ListScheduledTasks(ctx)
	if err != nil {
		t.Fatalf("ListScheduledTasks: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("tasks = %d, want 1", len(tasks))
	}
	if tasks[0].LastFiredAt == nil || !tasks[0].LastFiredAt.Equal(fired) {
		got := "<nil>"
		if tasks[0].LastFiredAt != nil {
			got = tasks[0].LastFiredAt.String()
		}
		t.Fatalf("LastFiredAt = %s, want %s", got, fired)
	}
}

func TestInsertReadyTaskAndRecordDispatchMissingScheduleRollsBack(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	project, err := store.EnsureSystemProject(ctx)
	if err != nil {
		t.Fatalf("EnsureSystemProject: %v", err)
	}
	slot := time.Date(2026, 5, 21, 10, 0, 0, 0, time.UTC)
	_, err = store.InsertReadyTaskAndRecordDispatch(ctx, project.ID, models.DraftTask{
		Title: "Orphan dispatch",
	}, "missing-schedule", slot)
	if err == nil {
		t.Fatal("InsertReadyTaskAndRecordDispatch: want error")
	}
	if !strings.Contains(err.Error(), "missing-schedule") {
		t.Fatalf("error = %v, want schedule id", err)
	}
	tasks, err := store.ListTasks(ctx, models.TaskFilter{})
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(tasks.Data) != 0 {
		t.Fatalf("tasks = %d, want 0 (tx rolled back)", len(tasks.Data))
	}
}

// A dispatch claims its entry: a one-shot fires once in all, and a cron entry
// once per slot, never for a slot older than the last one it fired.
func TestInsertReadyTaskAndRecordDispatchClaimsTheEntry(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	project, err := store.EnsureSystemProject(ctx)
	if err != nil {
		t.Fatalf("EnsureSystemProject: %v", err)
	}
	once := time.Date(2026, 5, 21, 9, 0, 0, 0, time.UTC)
	for _, e := range []models.ScheduledTask{
		{ID: "once", RunAfter: &once, Kind: models.ScheduledTaskKindDispatch, Enabled: true},
		{ID: "hourly", CronExpr: "0 * * * *", Kind: models.ScheduledTaskKindDispatch, Enabled: true},
	} {
		if err := store.UpsertScheduledTask(ctx, e); err != nil {
			t.Fatalf("UpsertScheduledTask %s: %v", e.ID, err)
		}
	}
	slot := time.Date(2026, 5, 21, 10, 0, 0, 0, time.UTC)
	dispatch := func(id string, at time.Time) error {
		_, err := store.InsertReadyTaskAndRecordDispatch(ctx, project.ID, models.DraftTask{Title: id}, id, at)
		return err
	}
	steps := []struct {
		id      string
		at      time.Time
		claimed bool
	}{
		{"once", slot, true},
		{"once", slot, false},
		{"once", slot.Add(time.Minute), false},
		{"hourly", slot, true},
		{"hourly", slot, false},
		{"hourly", slot.Add(time.Hour), true},
		{"hourly", slot, false}, // an older slot after a newer one
	}
	for i, s := range steps {
		err := dispatch(s.id, s.at)
		if s.claimed && err != nil {
			t.Fatalf("step %d (%s at %s): %v, want a claim", i, s.id, s.at, err)
		}
		if !s.claimed && !errors.Is(err, models.ErrScheduleAlreadyFired) {
			t.Fatalf("step %d (%s at %s): err = %v, want ErrScheduleAlreadyFired", i, s.id, s.at, err)
		}
	}
	tasks, err := store.ListTasks(ctx, models.TaskFilter{})
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(tasks.Data) != 3 {
		t.Fatalf("tasks = %d, want 3 (one-shot once, cron twice)", len(tasks.Data))
	}
}

// Ticks that both read a one-shot as unfired dispatch it at once. Exactly one
// claims it; the others get ErrScheduleAlreadyFired and create no task.
func TestConcurrentDispatchesClaimAOneShotOnce(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	project, err := store.EnsureSystemProject(ctx)
	if err != nil {
		t.Fatalf("EnsureSystemProject: %v", err)
	}
	once := time.Date(2026, 5, 21, 9, 0, 0, 0, time.UTC)
	if err := store.UpsertScheduledTask(ctx, models.ScheduledTask{
		ID: "once", RunAfter: &once, Kind: models.ScheduledTaskKindDispatch, Enabled: true,
	}); err != nil {
		t.Fatalf("UpsertScheduledTask: %v", err)
	}
	slot := time.Date(2026, 5, 21, 10, 0, 0, 0, time.UTC)
	const ticks = 8
	start := make(chan struct{})
	errs := make(chan error, ticks)
	var wg sync.WaitGroup
	for range ticks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := store.InsertReadyTaskAndRecordDispatch(ctx, project.ID, models.DraftTask{Title: "once"}, "once", slot)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	claimed := 0
	for err := range errs {
		switch {
		case err == nil:
			claimed++
		case !errors.Is(err, models.ErrScheduleAlreadyFired):
			t.Fatalf("dispatch: %v, want a claim or ErrScheduleAlreadyFired", err)
		}
	}
	tasks, err := store.ListTasks(ctx, models.TaskFilter{})
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if claimed != 1 || len(tasks.Data) != 1 {
		t.Fatalf("claims = %d, tasks = %d, want 1 and 1", claimed, len(tasks.Data))
	}
}

// A task that waits for its provider is READY but is not claimed until the wait
// is over; the claim uses the wait up (B-127).
func TestAWaitingTaskIsNotClaimedBeforeItsTime(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	_, tasks, err := store.MaterializePlan(ctx, models.DraftPlan{
		ProjectName: "waiting", Tasks: []models.DraftTask{{TempID: "a", Title: "waits"}, {TempID: "b", Title: "runs"}},
	})
	if err != nil {
		t.Fatalf("MaterializePlan: %v", err)
	}
	waiting := tasks[0].ID
	if tasks[0].Title != "waits" {
		waiting = tasks[1].ID
	}
	if err := store.ScheduleDeferredRequeue(ctx, waiting, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("ScheduleDeferredRequeue: %v", err)
	}
	claimed, err := store.ClaimNextReadyTasks(ctx, 5)
	if err != nil || len(claimed) != 1 || claimed[0].ID == waiting {
		t.Fatalf("claimed = %+v, %v; want only the task that does not wait", claimed, err)
	}
	if err := store.ScheduleDeferredRequeue(ctx, waiting, time.Now().Add(-time.Second)); err != nil {
		t.Fatalf("ScheduleDeferredRequeue: %v", err)
	}
	claimed, err = store.ClaimNextReadyTasks(ctx, 5)
	if err != nil || len(claimed) != 1 || claimed[0].ID != waiting {
		t.Fatalf("claimed = %+v, %v; want the task whose wait is over", claimed, err)
	}
	if rows, err := store.ListScheduledTasks(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("scheduled tasks = %+v, %v; want the used wait gone", rows, err)
	}
}

// waitingTask is a claimed task with a wait row as the scheduler lists it.
func waitingTask(t *testing.T, store *Store, runAfter time.Time) (models.Task, models.ScheduledTask) {
	t.Helper()
	ctx := context.Background()
	if _, _, err := store.MaterializePlan(ctx, models.DraftPlan{ProjectName: "waits", Tasks: []models.DraftTask{{Title: "a"}}}); err != nil {
		t.Fatalf("MaterializePlan: %v", err)
	}
	claimed, err := store.ClaimNextReadyTasks(ctx, 1)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claimed = %+v, %v; want one task", claimed, err)
	}
	if err := store.ScheduleDeferredRequeue(ctx, claimed[0].ID, runAfter); err != nil {
		t.Fatalf("ScheduleDeferredRequeue: %v", err)
	}
	rows, err := store.ListScheduledTasks(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("scheduled tasks = %+v, %v; want one wait", rows, err)
	}
	return claimed[0], rows[0]
}

// The scheduler acts on a wait it read earlier. A claim may have used it up
// since, or a new wait replaced it; the old one must not touch either.
func TestAStaleWaitMovesNoTaskAndDropsNoNewWait(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	task, stale := waitingTask(t, store, time.Now().Add(-time.Minute))
	stateIs := func(want models.TaskState) *models.Task {
		t.Helper()
		got, err := store.GetTask(ctx, task.ID)
		if err != nil || got.State != want {
			t.Fatalf("task = %+v, %v; want %s", got, err, want)
		}
		return got
	}
	if err := store.FireDeferredRequeue(ctx, stale); err != nil {
		t.Fatalf("FireDeferredRequeue: %v", err)
	}
	stateIs(models.TaskStateReady)

	if claimed, err := store.ClaimNextReadyTasks(ctx, 1); err != nil || len(claimed) != 1 {
		t.Fatalf("claimed = %+v, %v; want the task", claimed, err)
	}
	if err := store.FireDeferredRequeue(ctx, stale); err != nil {
		t.Fatalf("FireDeferredRequeue after a claim: %v", err)
	}
	queued := stateIs(models.TaskStateQueued)

	if _, err := store.UpdateTaskState(ctx, task.ID, queued.UpdatedAt, models.TaskStateReady); err != nil {
		t.Fatalf("UpdateTaskState: %v", err)
	}
	if err := store.ScheduleDeferredRequeue(ctx, task.ID, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("ScheduleDeferredRequeue: %v", err)
	}
	if err := store.FireDeferredRequeue(ctx, stale); err != nil {
		t.Fatalf("FireDeferredRequeue after a new wait: %v", err)
	}
	if claimed, err := store.ClaimNextReadyTasks(ctx, 1); err != nil || len(claimed) != 0 {
		t.Fatalf("claimed = %+v, %v; want the new wait kept", claimed, err)
	}
}

// A wait is for the old agent's provider, so a new agent gets the task at once.
// A QUEUED task keeps the row that moves it back to READY.
func TestReassigningAWaitingTaskEndsItsWait(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	seedProfile(t, store, ctx, "default")
	seedProfile(t, store, ctx, "researcher")
	task, _ := waitingTask(t, store, time.Now().Add(time.Hour))
	assign := func(agent string, updatedAt time.Time, waits int) *models.Task {
		t.Helper()
		got, err := store.AssignTaskAgent(ctx, task.ID, updatedAt, agent)
		if err != nil || got.AgentID != agent {
			t.Fatalf("AssignTaskAgent = %+v, %v", got, err)
		}
		if rows, err := store.ListScheduledTasks(ctx); err != nil || len(rows) != waits {
			t.Fatalf("scheduled tasks = %+v, %v; want %d", rows, err, waits)
		}
		return got
	}
	queued := assign("researcher", task.UpdatedAt, 1)
	ready, err := store.UpdateTaskState(ctx, task.ID, queued.UpdatedAt, models.TaskStateReady)
	if err != nil {
		t.Fatalf("UpdateTaskState: %v", err)
	}
	assign("default", ready.UpdatedAt, 0)
}
