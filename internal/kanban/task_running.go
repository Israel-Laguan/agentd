package kanban

import (
	"context"
	"fmt"
	"time"

	kdb "agentd/internal/kanban/db"
	"agentd/internal/models"
)

func (s *Store) MarkTaskRunning(
	ctx context.Context,
	id string,
	expectedUpdatedAt time.Time,
	pid int,
) (*models.Task, error) {
	return s.updateTaskRow(ctx, "mark task running", id, `
		UPDATE tasks
		SET state = ?, os_process_id = ?, started_at = ?, completed_at = NULL, last_heartbeat = ?, updated_at = ?
		WHERE id = ? AND updated_at = ? AND state = ?`,
		func(now string) []any {
			return []any{models.TaskStateRunning, pid, now, now, now,
				id, kdb.FormatTime(expectedUpdatedAt), models.TaskStateQueued}
		})
}

// updateTaskRow runs an update of one task and returns the row it wrote. The
// read is in the write's transaction, so a run never gets the version of a later
// run and with it the means to write over that run (B-138). args gets the time
// the write lock was taken.
func (s *Store) updateTaskRow(ctx context.Context, op, id, query string, args func(now string) []any) (*models.Task, error) {
	return s.notifyTask(retryOnBusy(ctx, func(ctx context.Context) (*models.Task, error) {
		tx, err := beginImmediate(ctx, s.db)
		if err != nil {
			return nil, fmt.Errorf("begin %s: %w", op, err)
		}
		defer func() { _ = tx.Rollback() }()
		result, err := tx.ExecContext(ctx, query, args(kdb.FormatTime(kdb.UTCNow()))...)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op, err)
		}
		if err := kdb.RequireRowsAffected(result, 1, models.ErrStateConflict); err != nil {
			return nil, err
		}
		task, err := selectTaskByID(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		return task, commitTx(tx, op)
	}))
}

func (s *Store) UpdateTaskHeartbeat(ctx context.Context, id string) error {
	return retryOnBusyNoResult(ctx, func(ctx context.Context) error {
		result, err := s.db.ExecContext(ctx, `
			UPDATE tasks
			SET last_heartbeat = ?
			WHERE id = ? AND state = ?`,
			kdb.FormatTime(kdb.UTCNow()), id, models.TaskStateRunning)
		if err != nil {
			return fmt.Errorf("update task heartbeat: %w", err)
		}
		return kdb.RequireRowsAffected(result, 1, models.ErrStateConflict)
	})
}
