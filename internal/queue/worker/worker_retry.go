package worker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"agentd/internal/models"
	"agentd/internal/queue/planning"
	"agentd/internal/queue/safety"
	"agentd/internal/sandbox"
)

// commit persists a successful sandbox result as the task's result.
func (w *Worker) commit(ctx context.Context, task models.Task, result sandbox.Result, err error) {
	_ = w.commitSucceeded(ctx, task, result, err)
}

// CommitTextWithProfile persists content as the task's result, routing it
// through the review and tiered handoffs first, and reports whether the
// content reached the board (or a human handoff).
func (w *Worker) CommitTextWithProfile(ctx context.Context, task models.Task, content string, profile *models.AgentProfile) bool {
	if profile != nil && profile.RequireReview {
		if done, err := w.tryFinalizeApprovedReview(ctx, task); err != nil {
			w.Emit(ctx, task, "ERROR", err.Error())
			w.FailHard(ctx, task, err)
			return false
		} else if done {
			return true
		}
		if !w.checkGoldenCriteria(ctx, task) {
			return false
		}
		return w.createReviewHandoff(ctx, task, content)
	}
	if w.runNeedsContextInterceptor(ctx, task, content) {
		return true
	}
	return w.commitSucceeded(ctx, task, sandbox.Result{
		Success: true,
		Stdout:  content,
	}, nil)
}

// commitSucceeded persists a successful sandbox result and reports whether the
// task result was written. Callers that must gate side effects on persistence
// (e.g. HITL consumption markers) should use this instead of commit.
func (w *Worker) commitSucceeded(ctx context.Context, task models.Task, result sandbox.Result, err error) bool {
	if safety.ClassifiesAsBreakerFailure(err) {
		w.HandleGatewayError(ctx, task, err)
		return false
	}
	if err != nil || !result.Success {
		w.handleAgentFailure(ctx, task, failurePayload(result, err))
		return false
	}
	// An ACP task makes no provider request of its own, so its completion is not
	// evidence the provider recovered. runACPExecution marks that context; a
	// completion on another path still records the provider outcome here.
	if skip, _ := ctx.Value(skipGlobalBreakerSuccessKey{}).(bool); skip {
		w.probeProviderIfHalfOpen(ctx)
	} else if w.breaker != nil {
		w.breaker.RecordSuccess()
	}
	payload := fmt.Sprintf("exit=%d duration=%s\n%s", result.ExitCode, result.Duration, result.Stdout)
	if _, updateErr := w.updateTaskResult(ctx, task, models.TaskResult{
		Success: true,
		Payload: payload,
	}); updateErr != nil {
		w.Emit(ctx, task, "ERROR", updateErr.Error())
		return false
	}
	return true
}

func (w *Worker) handleAgentFailure(ctx context.Context, task models.Task, payload string) {
	if w.sandboxScrubber != nil { // it goes to events, the split stage's provider and human tasks
		payload = w.sandboxScrubber.Scrub(payload)
	}
	attemptOf(ctx).err = payload
	retried, err := w.store.IncrementRetryCount(ctx, task.ID, task.UpdatedAt)
	if err != nil {
		w.Emit(ctx, task, "ERROR", err.Error())
		return
	}
	if w.tuner != nil {
		w.heal(ctx, *retried, payload)
		return
	}
	if retried.RetryCount < w.maxRetries {
		w.requeue(ctx, *retried, payload)
		return
	}
	w.evict(ctx, *retried, payload)
}

// heal takes the healing ladder's next step. TUNE marks a step that changes the
// next attempt: execRoute sends that attempt to the upgrade agent.
func (w *Worker) heal(ctx context.Context, task models.Task, payload string) {
	action := w.tuner.ForAttempt(task.RetryCount)
	switch action.Type {
	case planning.HealingActionSplit:
		project, profile, err := w.loadContext(ctx, task)
		if err != nil {
			w.Emit(ctx, task, "ERROR", err.Error())
			return
		}
		w.handleHealingSplit(ctx, task, *project, *profile, payload)
	case planning.HealingActionHuman:
		w.createHealingHandoff(ctx, task, action, payload)
	case planning.HealingActionUpgrade:
		w.Emit(ctx, task, "TUNE", fmt.Sprintf("attempt=%d step=%s agent=%s reason=%s", task.RetryCount, action.StepName, action.Agent, action.Reason))
		w.requeue(ctx, task, payload)
	default:
		w.requeue(ctx, task, payload)
	}
}

func (w *Worker) requeue(ctx context.Context, task models.Task, payload string) {
	from := []models.TaskState{models.TaskStateRunning, models.TaskStateQueued}
	attempt := attemptOf(ctx)
	attempt.err = cmp.Or(payload, attempt.err)
	// A stopped run retries nothing, so it writes no retry row (B-138).
	// shortcut: a stop between this read and the requeue still leaves the row, write both in one transaction if that shows up.
	if current, err := w.store.GetTask(ctx, task.ID); err == nil && (current.RunID != task.RunID || !stateIn(current.State, from)) {
		return
	}
	// Before the task is READY: a dispatch may claim it at once and start the next attempt's rows.
	if strings.TrimSpace(payload) != "" {
		w.timelineFor(ctx, task, "").Add("retry", "", payload)
		// The row opens the next attempt; free it before READY lets a dispatch claim it (T-087).
		w.endTimeline(ctx, task)
	}
	moved, err := RequeueTask(ctx, w.store, task, from...)
	if moved {
		attempt.result = attemptRetried
	}
	if err != nil && !errors.Is(err, models.ErrStateConflict) {
		w.Emit(ctx, task, "ERROR", err.Error())
	}
	if moved && strings.TrimSpace(payload) != "" {
		w.Emit(ctx, task, "RETRY", truncate(payload, 1000))
	}
}

func (w *Worker) evict(ctx context.Context, task models.Task, payload string) {
	updated, err := w.updateTaskResult(ctx, task, models.TaskResult{
		Success: false,
		Payload: truncate(payload, 1000),
	})
	if err != nil {
		w.Emit(ctx, task, "ERROR", err.Error())
		return
	}
	w.postFailureComment(ctx, task,
		fmt.Sprintf("Task stopped after %d failed attempt(s) (retry budget %d) and needs human attention.", task.RetryCount, w.maxRetries),
		payload)
	if _, err := w.store.UpdateTaskState(ctx, updated.ID, updated.UpdatedAt, models.TaskStateFailedRequiresHuman); err != nil {
		w.Emit(ctx, task, "ERROR", err.Error())
	}
	w.Emit(ctx, task, "POISON_PILL_HANDOFF", "Task evicted after "+fmt.Sprintf("%d", w.maxRetries)+" retries. Last error: "+truncate(payload, 500))
}

func (w *Worker) FailHard(ctx context.Context, task models.Task, err error) {
	ctx, cancel := pastDeadline(ctx)
	defer cancel()
	_, updateErr := w.updateTaskResult(ctx, task, models.TaskResult{
		Success: false,
		Payload: truncate(err.Error(), 1000),
	})
	if updateErr != nil {
		w.Emit(ctx, task, "ERROR", updateErr.Error())
	}
}

// failTerminal records a failed result and moves the task to a terminal state so
// it is not picked up again (used when healing handoffs are disabled or capped).
func (w *Worker) failTerminal(ctx context.Context, task models.Task, err error, state models.TaskState) {
	updated, updateErr := w.updateTaskResult(ctx, task, models.TaskResult{
		Success: false,
		Payload: truncate(err.Error(), 1000),
	})
	if updateErr != nil {
		w.Emit(ctx, task, "ERROR", updateErr.Error())
		return
	}
	w.postFailureComment(ctx, task, fmt.Sprintf("Task failed and will not be retried automatically (attempt %d).", task.RetryCount), err.Error())
	// UpdateTaskResult already moves RUNNING → FAILED; skip redundant transition.
	if state == models.TaskStateFailed {
		return
	}
	if _, stateErr := w.store.UpdateTaskState(ctx, updated.ID, updated.UpdatedAt, state); stateErr != nil {
		w.Emit(ctx, task, "ERROR", stateErr.Error())
	}
}

// probeProviderIfHalfOpen moves a HALF_OPEN global breaker on the provider
// probe's verdict. An ACP task makes no provider request, so without it a
// queue whose tasks all run on ACP agents would stay HALF_OPEN, one task at a
// time, until an operator reset. An error the breaker does not count leaves it
// HALF_OPEN.
func (w *Worker) probeProviderIfHalfOpen(ctx context.Context) {
	if w.breaker == nil || w.providerProbe == nil || w.breaker.State() != safety.BreakerHalfOpen {
		return
	}
	err := w.providerProbe(ctx)
	switch {
	case err == nil:
		w.breaker.RecordSuccess()
	case safety.ClassifiesAsBreakerFailure(err):
		w.breaker.RecordError(err)
	default:
		slog.WarnContext(ctx, "provider probe failed; breaker stays HALF_OPEN", "error", err)
	}
}
