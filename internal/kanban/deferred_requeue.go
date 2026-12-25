package kanban

import (
	"context"
	"fmt"
	"time"

	"agentd/internal/models"
)

// ScheduleDeferredRequeue makes a task wait until runAfter. A READY task is not
// claimed before that, and the scheduler, when enabled, moves a QUEUED one back
// to READY then. A new wait replaces the last one.
func (s *Store) ScheduleDeferredRequeue(ctx context.Context, taskID string, runAfter time.Time) error {
	id := "defer:" + taskID
	if err := s.DeleteScheduledTask(ctx, id); err != nil {
		return fmt.Errorf("reset deferred scheduled task %q: %w", id, err)
	}
	return s.UpsertScheduledTask(ctx, models.ScheduledTask{
		ID:           id,
		RunAfter:     &runAfter,
		Kind:         models.ScheduledTaskKindRequeue,
		TargetTaskID: taskID,
		Enabled:      true,
	})
}

// FireDeferredRequeue ends a wait that the scheduler read earlier, and moves its
// task from QUEUED to READY. It does nothing when a claim has used that wait up
// or a newer one has replaced it: the task is then no longer the wait's to move.
func (s *Store) FireDeferredRequeue(ctx context.Context, wait models.ScheduledTask) error {
	_, err := s.notifyTasks(retryOnBusy(ctx, func(ctx context.Context) ([]models.Task, error) {
		tx, err := beginImmediate(ctx, s.db)
		if err != nil {
			return nil, fmt.Errorf("begin deferred requeue: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
		result, err := tx.ExecContext(ctx, `DELETE FROM scheduled_tasks WHERE id = ? AND run_after = ?`,
			wait.ID, formatOptionalTime(wait.RunAfter))
		if err != nil {
			return nil, fmt.Errorf("use up deferred requeue %q: %w", wait.ID, err)
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return nil, err
		}
		tasks, err := selectTasksByIDs(ctx, tx, []string{wait.TargetTaskID})
		if err != nil {
			return nil, err
		}
		if len(tasks) == 0 || tasks[0].State != models.TaskStateQueued {
			return nil, commitTx(tx, "deferred requeue")
		}
		if err := updateTaskStateInTx(ctx, tx, &tasks[0], tasks[0].UpdatedAt, models.TaskStateReady, utcNow()); err != nil {
			return nil, err
		}
		if tasks, err = selectTasksByIDs(ctx, tx, []string{wait.TargetTaskID}); err != nil {
			return nil, err
		}
		return tasks, commitTx(tx, "deferred requeue")
	}))
	return err
}
