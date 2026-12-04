package migrations

import (
	"context"
	"database/sql"
	"fmt"
)

// migrateToV33 indexes events by (task_id, type): the timeline replay reads one
// task's TIMELINE rows (T-061), which share the events table.
func migrateToV33(ctx context.Context, db *sql.DB) error {
	exists, err := tableExists(ctx, db, "events")
	if err != nil {
		return fmt.Errorf("check events table for schema migration v33: %w", err)
	}
	if exists {
		if _, err := db.ExecContext(ctx, `
			CREATE INDEX IF NOT EXISTS idx_events_task_type ON events(task_id, type)`); err != nil {
			return fmt.Errorf("create events task/type index: %w", err)
		}
	}
	return setSchemaVersion(ctx, db, 33)
}
