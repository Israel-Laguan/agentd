package migrations

import (
	"context"
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

func TestMigrateToV33IndexesEventsByTaskAndType(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE settings(key TEXT PRIMARY KEY, value TEXT, updated_at TEXT);
		CREATE TABLE events(id TEXT PRIMARY KEY, task_id TEXT, type TEXT)`); err != nil {
		t.Fatal(err)
	}
	for range 2 { // idempotent
		if err := migrateToV33(context.Background(), db); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='idx_events_task_type'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("index count = %d, %v; want 1", n, err)
	}
	assertSchemaVersion(t, db, context.Background(), "33")
}

func TestMigrateToV33WithoutEventsTableOnlySetsTheVersion(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE settings(key TEXT PRIMARY KEY, value TEXT, updated_at TEXT)`); err != nil {
		t.Fatal(err)
	}
	if err := migrateToV33(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	assertSchemaVersion(t, db, context.Background(), "33")
}
