package migrations

import (
	"context"
	"database/sql"
	"fmt"
)

// migrateToV31 creates the project_memories table for agentd-owned,
// append-only project lessons written via the remember MCP tool (T-063).
func migrateToV31(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS project_memories (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id TEXT NOT NULL,
			entry      TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`); err != nil {
		return fmt.Errorf("create project_memories table: %w", err)
	}
	if _, err := db.ExecContext(ctx, `
		CREATE INDEX IF NOT EXISTS idx_project_memories_project_id_id
		ON project_memories(project_id, id)`); err != nil {
		return fmt.Errorf("create project_memories index: %w", err)
	}
	return setSchemaVersion(ctx, db, 31)
}
