package kanban

import (
	"context"
	"time"

	kdb "agentd/internal/kanban/db"
	"agentd/internal/models"
)

func (s *Store) IncrementRetryCount(
	ctx context.Context,
	id string,
	expectedUpdatedAt time.Time,
) (*models.Task, error) {
	return s.updateTaskRow(ctx, "increment retry count", id, `
		UPDATE tasks
		SET retry_count = retry_count + 1, updated_at = ?
		WHERE id = ? AND updated_at = ? AND state = ?`,
		func(now string) []any {
			return []any{now, id, kdb.FormatTime(expectedUpdatedAt), models.TaskStateRunning}
		})
}
