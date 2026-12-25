package worker

import (
	"context"
	"fmt"
	"time"

	"agentd/internal/agent/acp"
	"agentd/internal/models"
)

const (
	firstProviderWait = time.Minute
	maxProviderWait   = 30 * time.Minute
	// maxProviderWaits ends an outage that no longer looks short: 8 waits that
	// double up to the longest one take about 2 hours.
	maxProviderWaits = 8
	// maxRetryAfter is the longest wait an agent's error can ask for.
	maxRetryAfter = 24 * time.Hour
)

// waitForProvider requeues a task whose agent failed because its model provider
// refused for quota or is down. The wait is stored, so it survives a restart,
// and is no failed attempt of the task (B-127, B-128). A provider that stays
// away goes to a human.
//
// It does not touch the breakers: those watch the providers agentd itself
// calls, and an agent has its own.
func (w *Worker) waitForProvider(ctx context.Context, task models.Task, err error) {
	// shortcut: the count is in memory, so a restart starts it again; store it
	// if daemons restart often enough to put off the handoff.
	waited, _ := w.providerWaits.LoadAndDelete(task.ID)
	n, _ := waited.(int)
	wait := max(min(firstProviderWait<<n, maxProviderWait), acp.RetryAfter(err.Error()))
	store, ok := w.store.(models.ScheduledTaskStore)
	switch {
	case !ok:
		w.handoffOrFail(ctx, task, err)
		return
	case wait > maxRetryAfter:
		w.handoffOrFail(ctx, task, fmt.Errorf("the provider asks for a wait of more than %s: %w", maxRetryAfter, err))
		return
	case n >= maxProviderWaits:
		w.handoffOrFail(ctx, task, fmt.Errorf("gave up after %d waits for the agent's model provider: %w", n, err))
		return
	}
	until := time.Now().Add(wait).UTC()
	// Before the task is READY, or a dispatch could claim it at once.
	if waitErr := store.ScheduleDeferredRequeue(ctx, task.ID, until); waitErr != nil {
		w.Emit(ctx, task, "ERROR", waitErr.Error())
		w.handoffOrFail(ctx, task, err)
		return
	}
	w.providerWaits.Store(task.ID, n+1)
	w.requeue(ctx, task, fmt.Sprintf("the agent's model provider is not available; the task runs again after %s (wait %d of %d): %v",
		until.Format(time.RFC3339), n+1, maxProviderWaits, err))
}
