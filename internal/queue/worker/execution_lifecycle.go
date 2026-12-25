package worker

import (
	"agentd/internal/models"
	"context"
	"errors"
)

// registerRunCancel makes a task run cancellable by its task ID until done is
// called.
func (w *Worker) registerRunCancel(ctx context.Context, taskID string) (context.Context, context.CancelFunc, func()) {
	cancelCtx, cancel := context.WithCancel(ctx)
	deregister := w.canceller.Register(taskID, cancel)
	return cancelCtx, cancel, func() {
		cancel()
		deregister()
	}
}

// commitExecution applies coordinator checks to a completed execution before
// handing its result to review or persisting it.
func (w *Worker) commitExecution(ctx context.Context, task models.Task, project models.Project, profile models.AgentProfile, text string) bool {
	if w.runNeedsContextInterceptor(ctx, task, text) {
		return true
	}
	if !w.checkGoldenCriteria(ctx, task) {
		return false
	}
	ctx = context.WithValue(ctx, goldenCheckedKey{}, task.ID)
	if err := w.VerifyPostConditions(task, project); err != nil {
		w.failTerminal(ctx, task, err, models.TaskStateFailedRequiresHuman)
		return false
	}
	if err := w.VerifyBreakdownComplete(ctx, task); err != nil {
		if errors.Is(err, models.ErrBreakdownIncomplete) {
			w.failTerminal(ctx, task, err, models.TaskStateFailedRequiresHuman)
		} else {
			w.handleAgentFailure(ctx, task, err.Error())
		}
		return false
	}
	return w.CommitTextWithProfile(ctx, task, text, &profile)
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "...[truncated]"
}
