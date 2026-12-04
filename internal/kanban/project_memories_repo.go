package kanban

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"unicode/utf8"

	"agentd/internal/models"
)

var _ models.ProjectMemoryStore = (*Store)(nil)

// AppendProjectMemories appends entries for projectID and drops whole oldest
// entries whenever the total character count (including newline separators)
// exceeds maxChars.
func (s *Store) AppendProjectMemories(ctx context.Context, projectID string, entries []string, maxChars int) error {
	if strings.TrimSpace(projectID) == "" {
		return fmt.Errorf("project_id is required")
	}
	if len(entries) == 0 {
		return nil
	}
	for _, entry := range entries {
		if maxChars > 0 && utf8.RuneCountInString(entry) > maxChars {
			return fmt.Errorf("project memory entry exceeds character limit %d", maxChars)
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin project memory tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	now := formatTime(utcNow())
	for _, entry := range entries {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO project_memories (project_id, entry, created_at)
			VALUES (?, ?, ?)`, projectID, entry, now); err != nil {
			return fmt.Errorf("insert project memory: %w", err)
		}
	}
	if maxChars > 0 {
		if err := trimProjectMemoriesTx(ctx, tx, projectID, maxChars); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit project memory tx: %w", err)
	}
	return nil
}

func trimProjectMemoriesTx(ctx context.Context, tx *sql.Tx, projectID string, maxChars int) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, entry FROM project_memories
		WHERE project_id = ?
		ORDER BY id DESC`, projectID)
	if err != nil {
		return fmt.Errorf("scan project memories for cap: %w", err)
	}
	var total int
	var cutoffID int64
	var dropBefore bool
	var kept bool
	for rows.Next() {
		var id int64
		var entry string
		if err := rows.Scan(&id, &entry); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan project memory row: %w", err)
		}
		cost := utf8.RuneCountInString(entry)
		if kept {
			cost++ // newline between entries
		}
		if total+cost > maxChars {
			cutoffID = id
			dropBefore = true
			break
		}
		total += cost
		kept = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate project memories: %w", err)
	}
	_ = rows.Close()

	if !dropBefore {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM project_memories
		WHERE project_id = ? AND id <= ?`, projectID, cutoffID); err != nil {
		return fmt.Errorf("trim old project memories: %w", err)
	}
	return nil
}

// ListProjectMemories returns remembered lessons for projectID in insertion
// order (oldest first).
func (s *Store) ListProjectMemories(ctx context.Context, projectID string) ([]string, error) {
	if strings.TrimSpace(projectID) == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT entry FROM project_memories
		WHERE project_id = ?
		ORDER BY id ASC`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list project memories: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []string
	for rows.Next() {
		var entry string
		if err := rows.Scan(&entry); err != nil {
			return nil, fmt.Errorf("scan project memory: %w", err)
		}
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate project memories: %w", err)
	}
	return out, nil
}
