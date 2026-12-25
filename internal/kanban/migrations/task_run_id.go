package migrations

import (
	"context"
	"database/sql"
	"fmt"
)

// migrateToV34 adds tasks.run_id: the number of the task's latest claim. Each
// claim raises it, so a stop can name the run it means and not a later one (B-138).
func migrateToV34(ctx context.Context, db *sql.DB) error {
	exists, err := tableExists(ctx, db, "tasks")
	if err != nil {
		return fmt.Errorf("check tasks table: %w", err)
	}
	if !exists {
		return setSchemaVersion(ctx, db, 34)
	}
	has, err := tableHasColumn(ctx, db, "tasks", "run_id")
	if err != nil {
		return fmt.Errorf("check tasks.run_id column: %w", err)
	}
	if !has {
		if _, err := db.ExecContext(ctx, `ALTER TABLE tasks ADD COLUMN run_id INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add tasks.run_id column: %w", err)
		}
	}
	return setSchemaVersion(ctx, db, 34)
}
