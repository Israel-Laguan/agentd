package migrations

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestProjectMemoryV32Upgrade(t *testing.T) {
	for _, orphan := range []bool{false, true} {
		t.Run(map[bool]string{false: "preserves and cascades", true: "orphan rolls back"}[orphan], func(t *testing.T) {
			db, err := sql.Open("sqlite", ":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			db.SetMaxOpenConns(1)
			ctx := context.Background()
			_, err = db.Exec(`PRAGMA foreign_keys=ON;
				CREATE TABLE projects(id TEXT PRIMARY KEY);
				CREATE TABLE settings(key TEXT PRIMARY KEY, value TEXT, updated_at TEXT);
				INSERT INTO settings VALUES ('schema_version','31','');
				CREATE TABLE project_memories(id INTEGER PRIMARY KEY AUTOINCREMENT, project_id TEXT NOT NULL, entry TEXT NOT NULL, created_at TEXT NOT NULL);
				INSERT INTO projects VALUES ('p');`)
			if err != nil {
				t.Fatal(err)
			}
			id := "p"
			if orphan {
				id = "missing"
			}
			if _, err := db.Exec(`INSERT INTO project_memories(project_id, entry, created_at) VALUES (?, 'lesson', 'now')`, id); err != nil {
				t.Fatal(err)
			}
			addSecondOrphan(t, db, orphan)
			err = migrateToV32(ctx, db)
			if orphan {
				assertOrphanRollback(t, db, err)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var ddl, entry string
			if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE name='project_memories'`).Scan(&ddl); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow(`SELECT entry FROM project_memories`).Scan(&entry); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(ddl, "STRICT") || entry != "lesson" {
				t.Fatalf("migration lost schema or entry: %s %s", ddl, entry)
			}
			if _, err := db.Exec(`DELETE FROM projects WHERE id='p'`); err != nil {
				t.Fatal(err)
			}
			var n int
			if err := db.QueryRow(`SELECT count(*) FROM project_memories`).Scan(&n); err != nil || n != 0 {
				t.Fatalf("cascade: %d, %v", n, err)
			}
		})
	}
}

func addSecondOrphan(t *testing.T, db *sql.DB, orphan bool) {
	t.Helper()
	if orphan {
		if _, err := db.Exec(`INSERT INTO project_memories(project_id, entry, created_at) VALUES ('missing2', 'lesson2', 'now')`); err != nil {
			t.Fatal(err)
		}
	}
}

func assertOrphanRollback(t *testing.T, db *sql.DB, migrationErr error) {
	t.Helper()
	if migrationErr == nil {
		t.Fatal("orphan should fail migration")
	}
	if !strings.Contains(migrationErr.Error(), "2 orphaned project memory entries") {
		t.Fatalf("migration error should report orphan count: %v", migrationErr)
	}
	var version, entry string
	if err := db.QueryRow(`SELECT value FROM settings WHERE key='schema_version'`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT entry FROM project_memories ORDER BY id LIMIT 1`).Scan(&entry); err != nil {
		t.Fatal(err)
	}
	if version != "31" || entry != "lesson" {
		t.Fatalf("rollback: %s %s", version, entry)
	}
}
