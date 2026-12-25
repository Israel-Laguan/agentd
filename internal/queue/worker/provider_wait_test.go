package worker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"agentd/internal/agent/acp"
	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/models"
	"agentd/internal/queue/safety"
	"agentd/internal/stage"
	"agentd/internal/testutil"
)

// requireWait fails unless the task waits want, counted from a moment after
// since; 0 is no wait at all.
func requireWait(t *testing.T, store *testutil.FakeKanbanStore, id string, since time.Time, want time.Duration) {
	t.Helper()
	rows, err := store.ListScheduledTasks(context.Background())
	if err != nil {
		t.Fatalf("ListScheduledTasks: %v", err)
	}
	for _, row := range rows {
		if row.TargetTaskID != id {
			continue
		}
		if want == 0 || row.RunAfter.Before(since.Add(want)) || row.RunAfter.After(time.Now().Add(want)) {
			t.Fatalf("the task waits until %s; want %s after the failure (%s)", row.RunAfter, want, since)
		}
		return
	}
	if want != 0 {
		t.Fatalf("the task does not wait; want %s", want)
	}
}

// B-127, B-128: a provider that refuses or is down behind the agent makes the
// task wait. That is no failed attempt, and no breaker of agentd's own hears it.
func TestAnAgentsProviderErrorMakesTheTaskWait(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		message string
		want    time.Duration
	}{
		"quota with a time": {"429 Too Many Requests: refused (retry after 1h0m0s)", time.Hour},
		"quota":             {"429 Too Many Requests", firstProviderWait},
		"outage":            {"model API: 503 Service Unavailable", firstProviderWait},
		"silent model":      {"the model API sent nothing for 4m0s", firstProviderWait},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, store, task, project, profile, _, _ := acpFixture(t, fakeagent.Script(fakeagent.Step{Error: tc.message}), false)
			w.breaker, w.providerBreakers = safety.NewCircuitBreaker(), safety.NewProviderBreakers()
			since := time.Now()
			w.dispatchProcess(context.Background(), task, project, profile)

			got, err := store.GetTask(context.Background(), task.ID)
			if err != nil || got.State != models.TaskStateReady || got.RetryCount != 0 {
				t.Fatalf("task = %+v, %v; want READY with no retry spent", got, err)
			}
			requireWait(t, store, task.ID, since, tc.want)
			if claimed, err := store.ClaimNextReadyTasks(context.Background(), 5); err != nil || len(claimed) != 0 {
				t.Errorf("claimed = %+v, %v; want none during the wait", claimed, err)
			}
			if n, m := w.breaker.FailureCount(), w.providerBreakers.Get(profile.Provider).FailureCount(); n != 0 || m != 0 {
				t.Errorf("breaker failures = %d global, %d provider; want none", n, m)
			}
		})
	}
}

// The waits grow to a limit; then the task goes to a human.
func TestProviderWaitsGrowAndEndWithAHuman(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w, store, task, _, _, _, _ := acpFixture(t, "work", false)
	w.healingEnabled = true
	down := fmt.Errorf("%w: %w: 503", models.ErrLLMUnreachable, acp.ErrProvider)
	run := func(err error) *models.Task {
		t.Helper()
		current, getErr := store.GetTask(ctx, task.ID)
		if getErr != nil {
			t.Fatalf("GetTask: %v", getErr)
		}
		running, runErr := store.MarkTaskRunning(ctx, task.ID, current.UpdatedAt, 1)
		if runErr != nil {
			t.Fatalf("MarkTaskRunning: %v", runErr)
		}
		w.HandleGatewayError(ctx, *running, err)
		after, getErr := store.GetTask(ctx, task.ID)
		if getErr != nil {
			t.Fatalf("GetTask: %v", getErr)
		}
		return after
	}
	for i, minutes := range []time.Duration{1, 2, 4, 8, 16, 30, 30, 30} {
		since := time.Now()
		if got := run(down); got.State != models.TaskStateReady {
			t.Fatalf("failure %d: state = %s; want READY", i+1, got.State)
		}
		requireWait(t, store, task.ID, since, minutes*time.Minute)
	}
	if got := run(down); got.State != models.TaskStateBlocked || got.RetryCount != 0 {
		t.Fatalf("after %d waits: state = %s, retries = %d; want BLOCKED on a human", maxProviderWaits, got.State, got.RetryCount)
	}
}

func TestAProviderWaitOfDaysGoesToAHumanAtOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w, store, task, _, _, _, _ := acpFixture(t, "work", false)
	w.healingEnabled = true
	w.HandleGatewayError(ctx, task, fmt.Errorf("%w: %w: retry after 72h", models.ErrLLMQuotaExceeded, acp.ErrProvider))
	got, err := store.GetTask(ctx, task.ID)
	if err != nil || got.State != models.TaskStateBlocked {
		t.Fatalf("task = %+v, %v; want BLOCKED", got, err)
	}
	children, err := store.ListChildTasks(ctx, task.ID)
	if err != nil || len(children) != 1 || !strings.Contains(children[0].Description, "provider of this task's agent") {
		t.Fatalf("human tasks = %+v, %v; want one that names the agent's provider", children, err)
	}
	requireWait(t, store, task.ID, time.Now(), 0)
}

// Only waits in a row count: any other end of a run starts the count again.
func TestAnotherErrorEndsTheWaitsInARow(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*Worker, models.Task){
		"a failure that retries": func(w *Worker, task models.Task) {
			w.HandleGatewayError(context.Background(), task, errors.New("tool crashed"))
		},
		"a failure before the agent ran": func(w *Worker, task models.Task) {
			w.FailHard(context.Background(), task, errors.New("missing credentials"))
		},
	} {
		w, _, task, _, _, _, _ := acpFixture(t, "work", false)
		w.providerWaits.Store(task.ID, 3)
		end(w, task)
		if n, ok := w.providerWaits.Load(task.ID); ok {
			t.Errorf("%s: %v waits still counted; want none", name, n)
		}
	}
}

// An agent's provider error keeps its class through the driver's wrapping.
func TestProviderErrorsStayClassified(t *testing.T) {
	t.Parallel()
	_, err := runACPStage(t, fakeACPAgent(t, nil), stage.AccessWrite, false, fakeagent.Step{Error: "Overloaded"})
	if !errors.Is(err, acp.ErrProvider) || !errors.Is(err, models.ErrLLMUnreachable) {
		t.Fatalf("err = %v; want an outage of the agent's provider", err)
	}
}
