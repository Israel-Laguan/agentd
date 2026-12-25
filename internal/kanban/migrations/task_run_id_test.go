package migrations

import (
	"context"
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

// B-138: an existing task starts at run 0, and a second pass changes nothing.
func TestMigrationAddsTheTaskRunID(t *testing.T) {
	db, err := sql.Open("sqlite", "file:migrate-v34?mode=memory&cache=shared")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, v7SchemaSQL); err != nil {
		t.Fatalf("create v7 schema: %v", err)
	}
	if err := Run(ctx, db, t.TempDir()); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	assertRunID := func(want int) {
		t.Helper()
		var got int
		if err := db.QueryRowContext(ctx, `SELECT run_id FROM tasks WHERE id = 'task'`).Scan(&got); err != nil {
			t.Fatalf("read run_id: %v", err)
		}
		if got != want {
			t.Fatalf("run_id = %d, want %d", got, want)
		}
	}
	assertRunID(0)
	if _, err := db.ExecContext(ctx, `UPDATE tasks SET run_id = 7 WHERE id = 'task'`); err != nil {
		t.Fatal(err)
	}
	if err := migrateToV34(ctx, db); err != nil {
		t.Fatalf("second migrateToV34: %v", err)
	}
	assertRunID(7)
	assertSchemaVersion(t, db, ctx, "34")
}
