package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// schema.sql mirrors every column the migrations add to a table it defines, so
// a fresh database reads its shape from one file (T-076, PR 194 review). Tables
// only a migration creates (scheduled_tasks, the FTS index) are not mirrored.
func TestSchemaSQLMirrorsMigratedColumnsOfItsTables(t *testing.T) {
	dir := t.TempDir()
	migrated, err := Open(filepath.Join(dir, "t.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = migrated.Close() }()
	fresh, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fresh.Close() }()
	schema, err := schemaFS.ReadFile(schemaFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.ExecContext(context.Background(), string(schema)); err != nil {
		t.Fatal(err)
	}

	inSchema := tableColumns(t, fresh)
	for table, cols := range tableColumns(t, migrated) {
		have, ok := inSchema[table]
		if !ok {
			continue
		}
		for col := range cols {
			if !have[col] {
				t.Errorf("schema.sql lacks %s.%s, which a migration adds", table, col)
			}
		}
	}
}

func tableColumns(t *testing.T, db *sql.DB) map[string]map[string]bool {
	t.Helper()
	rows, err := db.Query(`SELECT m.name, p.name FROM sqlite_master m JOIN pragma_table_info(m.name) p WHERE m.type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]map[string]bool{}
	for rows.Next() {
		var table, col string
		if err := rows.Scan(&table, &col); err != nil {
			t.Fatal(err)
		}
		if out[table] == nil {
			out[table] = map[string]bool{}
		}
		out[table][col] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
