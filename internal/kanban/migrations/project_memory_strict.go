package migrations

import (
	"context"
	"database/sql"
	"fmt"
)

// migrateToV32 preserves existing lessons while enforcing project ownership.
// Orphaned rows cause the migration to fail instead of silently discarding data.
func migrateToV32(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin project memory migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	queries := []string{
		`CREATE TABLE project_memories_v32 (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
			entry TEXT NOT NULL,
			created_at TEXT NOT NULL
		) STRICT`,
		`INSERT INTO project_memories_v32 (id, project_id, entry, created_at)
		 SELECT id, project_id, entry, created_at FROM project_memories`,
		`DROP TABLE project_memories`,
		`ALTER TABLE project_memories_v32 RENAME TO project_memories`,
		`CREATE INDEX idx_project_memories_project_id_id ON project_memories(project_id, id)`,
		`UPDATE settings SET value = '32', updated_at = datetime('now') WHERE key = 'schema_version'`,
	}
	for _, query := range queries {
		if _, err := tx.ExecContext(ctx, query); err != nil {
			return fmt.Errorf("migrate project memories to v32: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit project memory migration: %w", err)
	}
	return nil
}
