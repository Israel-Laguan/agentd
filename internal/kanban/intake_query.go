package kanban

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentd/internal/models"
)

func (s *Store) ListUnprocessedHumanComments(ctx context.Context) ([]models.CommentRef, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.id, e.id, e.payload, e.created_at
		FROM tasks t
		JOIN events e ON e.task_id = t.id AND e.type = ?
		WHERE t.assignee = ?
		  AND t.state IN (?, ?, ?, ?)
		  AND (e.payload LIKE 'USER:%' OR e.payload LIKE 'Human:%')
		  AND NOT EXISTS (
		    SELECT 1 FROM events done
		    WHERE done.task_id = t.id
		      AND done.type = ?
		      AND done.payload = e.id
		  )
		ORDER BY e.created_at`, models.EventTypeComment, models.TaskAssigneeHuman,
		models.TaskStateInConsideration,
		models.TaskStateCompleted, models.TaskStateFailed, models.TaskStateFailedRequiresHuman,
		models.EventTypeCommentIntake)
	if err != nil {
		return nil, fmt.Errorf("list unprocessed human comments: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanCommentRefs(rows)
}

func scanCommentRefs(rows *sql.Rows) ([]models.CommentRef, error) {
	var refs []models.CommentRef
	for rows.Next() {
		var ref models.CommentRef
		var createdAt string
		if err := rows.Scan(&ref.TaskID, &ref.CommentEventID, &ref.Body, &createdAt); err != nil {
			return nil, fmt.Errorf("scan comment intake ref: %w", err)
		}
		ref.Body = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(ref.Body, "USER:"), "Human:"))
		updated, err := parseTime(createdAt)
		if err != nil {
			return nil, err
		}
		ref.UpdatedAt = updated
		refs = append(refs, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate comment intake refs: %w", err)
	}
	return refs, nil
}

func (s *Store) MarkCommentProcessed(ctx context.Context, taskID, commentEventID string) error {
	task, err := s.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	now := utcNow()
	if err := insertCommentProcessed(ctx, s.db, taskID, task.ProjectID, commentEventID, now); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `
		UPDATE tasks
		SET assignee = ?, updated_at = ?
		WHERE id = ?`,
		models.TaskAssigneeSystem, formatTime(now), taskID); err != nil {
		return fmt.Errorf("release comment task to system: %w", err)
	}
	_, _ = s.notifyTask(s.GetTask(ctx, taskID))
	return nil
}

// insertCommentProcessed records that intake is done with a comment.
func insertCommentProcessed(ctx context.Context, q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, taskID, projectID, commentEventID string, now time.Time) error {
	if _, err := q.ExecContext(ctx, `
		INSERT INTO events (id, project_id, task_id, type, payload, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		uuid.NewString(), projectID, taskID, models.EventTypeCommentIntake, commentEventID, formatTime(now), formatTime(now)); err != nil {
		return fmt.Errorf("mark comment processed: %w", err)
	}
	return nil
}
