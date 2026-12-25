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

func (s *Store) AddComment(ctx context.Context, c models.Comment) error {
	if c.ID == "" {
		c.ID = uuid.NewString()
	}

	return retryOnBusyNoResult(ctx, func(ctx context.Context) error {
		now := utcNow()
		tx, err := beginImmediate(ctx, s.db)
		if err != nil {
			return fmt.Errorf("begin add comment: %w", err)
		}
		defer func() { _ = tx.Rollback() }()

		task, err := selectTaskByID(ctx, tx, c.TaskID)
		if err != nil {
			return fmt.Errorf("resolve task for comment: %w", err)
		}
		if err := insertCommentEvent(ctx, tx, c.TaskID, task.ProjectID, c, now); err != nil {
			return err
		}
		author := models.NormalizeCommentAuthor(string(c.Author))
		if author != models.CommentAuthorUser {
			return commitTx(tx, "add comment")
		}
		if task.IsHumanDecision() {
			// The answer to agentd's own question: intake must not plan from it,
			// and the subtask stays with the human, who completes it (B-122).
			if err := insertCommentProcessed(ctx, tx, c.TaskID, task.ProjectID, c.ID, now); err != nil {
				return err
			}
			return commitTx(tx, "add answer")
		}
		// A comment on a finished task leaves it finished: yanking it into
		// IN_CONSIDERATION made intake re-execute the parent and gate its own
		// follow-ups behind that re-run (B-041). The assignee flip still lets
		// intake discover the comment.
		next, live := task.State, !task.State.Terminal()
		if live {
			next = models.TaskStateInConsideration
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE tasks
			SET state = ?, assignee = ?, updated_at = ?
			WHERE id = ?`,
			next, models.TaskAssigneeHuman, formatTime(now), c.TaskID); err != nil {
			return fmt.Errorf("flag task for intake: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit add comment: %w", err)
		}
		if live && s.canceller != nil {
			s.canceller.Cancel(c.TaskID, task.RunID)
		}
		return nil
	})
}

func insertCommentEvent(ctx context.Context, tx *immediateTx, taskID, projectID string, c models.Comment, now time.Time) error {
	if c.ID == "" {
		c.ID = uuid.NewString()
	}
	if strings.TrimSpace(c.Body) == "" {
		c.Body = strings.TrimSpace(c.Content)
	}
	author := models.NormalizeCommentAuthor(string(c.Author))
	payload := models.FormatCommentPayload(author, c.Body)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO events (id, project_id, task_id, type, payload, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		c.ID, projectID, taskID, models.EventTypeComment, payload, formatTime(now), formatTime(now)); err != nil {
		return fmt.Errorf("add comment event: %w", err)
	}
	return nil
}

// AddCommentAndPause satisfies the proposal-aligned board contract by forcing a
// human-authored pause transition through the existing AddComment workflow.
func (s *Store) AddCommentAndPause(ctx context.Context, taskID string, comment models.Comment) error {
	comment.TaskID = taskID
	if strings.TrimSpace(string(comment.Author)) == "" {
		comment.Author = models.CommentAuthorUser
	}
	if strings.TrimSpace(comment.Body) == "" && strings.TrimSpace(comment.Content) != "" {
		comment.Body = comment.Content
	}
	if strings.TrimSpace(comment.Content) == "" && strings.TrimSpace(comment.Body) != "" {
		comment.Content = comment.Body
	}
	return s.AddComment(ctx, comment)
}

func (s *Store) ListComments(ctx context.Context, taskID string) ([]models.Comment, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, task_id, payload, created_at, updated_at
		FROM events
		WHERE task_id = ? AND type = ? AND updated_at NOT LIKE 'CURATED:%'
		ORDER BY created_at`, taskID, models.EventTypeComment)
	if err != nil {
		return nil, fmt.Errorf("list comments: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanComments(rows)
}

func (s *Store) ListCommentsSince(ctx context.Context, taskID string, since time.Time) ([]models.Comment, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, task_id, payload, created_at, updated_at
		FROM events
		WHERE task_id = ? AND type = ? AND updated_at > ? AND updated_at NOT LIKE 'CURATED:%'
		ORDER BY updated_at, created_at`, taskID, models.EventTypeComment, formatTime(since.UTC()))
	if err != nil {
		return nil, fmt.Errorf("list comments since: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanComments(rows)
}

func scanComments(rows *sql.Rows) ([]models.Comment, error) {
	var comments []models.Comment
	for rows.Next() {
		var comment models.Comment
		var payload, createdAt, updatedAt string
		if err := rows.Scan(&comment.ID, &comment.TaskID, &payload, &createdAt, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan comment: %w", err)
		}
		author, body := models.SplitCommentPayload(payload)
		comment.Author, comment.Body = models.NormalizeCommentAuthor(author), body
		comment.Content = comment.Body
		created, err := parseTime(createdAt)
		if err != nil {
			return nil, err
		}
		updated, err := parseTime(updatedAt)
		if err != nil {
			return nil, err
		}
		comment.CreatedAt = created
		comment.UpdatedAt = updated
		comments = append(comments, comment)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate comments: %w", err)
	}
	return comments, nil
}

// ListEventsByTask lists a task's events except its TIMELINE rows, which
// ListTimelineByTask reads: curation and every prompt reader want only the former.
func (s *Store) ListEventsByTask(ctx context.Context, taskID string) ([]models.Event, error) {
	const where = `task_id = ? AND type != 'TIMELINE' AND updated_at NOT LIKE 'CURATED:%'`
	events, err := s.listTaskEvents(ctx, where, taskID)
	return events, err
}

// ListTimelineByTask lists a task's TIMELINE rows, oldest first (T-061).
func (s *Store) ListTimelineByTask(ctx context.Context, taskID string) ([]models.Event, error) {
	const where = `task_id = ? AND type = 'TIMELINE'`
	events, err := s.listTaskEvents(ctx, where, taskID)
	return events, err
}

func (s *Store) listTaskEvents(ctx context.Context, where, taskID string) ([]models.Event, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, project_id, task_id, type, payload, created_at, updated_at
		FROM events WHERE `+where+` ORDER BY rowid`, taskID)
	if err != nil {
		return nil, fmt.Errorf("list events by task: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanEvents(rows)
}

func scanEvents(rows *sql.Rows) ([]models.Event, error) {
	var out []models.Event
	for rows.Next() {
		var e models.Event
		var taskID sql.NullString
		var createdAt, updatedAt string
		if err := rows.Scan(&e.ID, &e.ProjectID, &taskID, &e.Type, &e.Payload, &createdAt, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}
		e.TaskID = taskID
		created, err := parseTime(createdAt)
		if err != nil {
			return nil, err
		}
		e.CreatedAt = created
		if updatedAt != "" {
			updated, err := parseTime(updatedAt)
			if err != nil {
				return nil, err
			}
			e.UpdatedAt = updated
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate events: %w", err)
	}
	return out, nil
}

const curatedPrefix = "CURATED:"

func (s *Store) MarkEventsCurated(ctx context.Context, taskID string) error {
	now := utcNow()
	sentinel := curatedPrefix + formatTime(now)
	_, err := s.db.ExecContext(ctx, `
		UPDATE events SET updated_at = ?
		WHERE task_id = ? AND type != 'TIMELINE' AND updated_at NOT LIKE 'CURATED:%'`,
		sentinel, taskID)
	if err != nil {
		return fmt.Errorf("mark events curated: %w", err)
	}
	return nil
}

func (s *Store) DeleteCuratedEvents(ctx context.Context, taskID string) error {
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM events
		WHERE task_id = ? AND updated_at LIKE 'CURATED:%'`,
		taskID)
	if err != nil {
		return fmt.Errorf("delete curated events: %w", err)
	}
	return nil
}

// AppendEvent inserts an event row. normalizeEvent runs once, before the retry
// loop, so every attempt reuses the same event.ID -- a BUSY attempt never
// committed, and the replay carries the same id rather than a fresh one.
// TOKEN_USAGE events are the source the rolling
// budget is rehydrated from, so a drop here is silent budget drift (SP-009).
func (s *Store) AppendEvent(ctx context.Context, e models.Event) error {
	event, err := normalizeEvent(e)
	if err != nil {
		return err
	}
	err = retryOnBusyNoResult(ctx, func(ctx context.Context) error {
		_, execErr := s.db.ExecContext(ctx, `
			INSERT INTO events (id, project_id, task_id, type, payload, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			event.ID, event.ProjectID, nullString(event.TaskID), event.Type, event.Payload,
			formatTime(event.CreatedAt), formatTime(event.UpdatedAt))
		return execErr
	})
	if err != nil {
		return fmt.Errorf("append event: %w", err)
	}
	return nil
}

func normalizeEvent(e models.Event) (models.Event, error) {
	now := utcNow()
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = now
	}
	e.UpdatedAt = now
	if strings.TrimSpace(e.ProjectID) == "" {
		return models.Event{}, fmt.Errorf("%w: event project id is required", models.ErrInvalidDraftPlan)
	}
	if strings.TrimSpace(string(e.Type)) == "" {
		return models.Event{}, fmt.Errorf("%w: event type is required", models.ErrInvalidDraftPlan)
	}
	return e, nil
}
