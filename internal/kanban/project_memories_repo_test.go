package kanban

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectMemoriesAppendListAndCap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "agentd.db"), t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewStore(db, t.TempDir())
	for _, id := range []string{"p1", "p2"} {
		if _, err := db.ExecContext(ctx, `INSERT INTO projects (id, name, original_input, workspace_path, created_at, updated_at) VALUES (?, ?, '', ?, datetime('now'), datetime('now'))`, id, id, filepath.Join(t.TempDir(), id)); err != nil {
			t.Fatalf("insert project: %v", err)
		}
	}

	if err := store.AppendProjectMemories(ctx, "p1", []string{"first", "second"}, 4000); err != nil {
		t.Fatalf("AppendProjectMemories: %v", err)
	}
	got, err := store.ListProjectMemories(ctx, "p1")
	if err != nil {
		t.Fatalf("ListProjectMemories: %v", err)
	}
	if len(got) != 2 || got[0] != "first" || got[1] != "second" {
		t.Fatalf("got = %v; want [first second]", got)
	}

	// Exceeding maxChars drops whole oldest entries.
	long1 := "A:" + strings.Repeat("a", 198)
	long2 := "B:" + strings.Repeat("b", 198)
	long3 := "C:" + strings.Repeat("c", 198)
	if err := store.AppendProjectMemories(ctx, "p2", []string{long1, long2, long3}, 450); err != nil {
		t.Fatalf("AppendProjectMemories cap: %v", err)
	}
	got2, err := store.ListProjectMemories(ctx, "p2")
	if err != nil {
		t.Fatalf("ListProjectMemories p2: %v", err)
	}
	if len(got2) != 2 || got2[0] != long2 || got2[1] != long3 {
		t.Fatalf("got2 len=%d; want [long2 long3]", len(got2))
	}
	assertProjectMemoryBoundaries(t, ctx, store)

	assertProjectMemoryCascade(t, ctx, db, store)
}

func assertProjectMemoryBoundaries(t *testing.T, ctx context.Context, store *Store) {
	t.Helper()
	if err := store.AppendProjectMemories(ctx, "p1", []string{"éé", "猫"}, 4); err != nil {
		t.Fatal(err)
	}
	got, err := store.ListProjectMemories(ctx, "p1")
	if err != nil || len(got) != 2 || got[0] != "éé" || got[1] != "猫" {
		t.Fatalf("exact unicode cap: %v, %v", got, err)
	}
	if err := store.AppendProjectMemories(ctx, "p1", []string{"12345"}, 4); err == nil {
		t.Fatal("oversized entry accepted")
	}
	got, _ = store.ListProjectMemories(ctx, "p1")
	if len(got) != 2 || got[0] != "éé" {
		t.Fatalf("rejected entry changed stored memories: %v", got)
	}
}

func assertProjectMemoryCascade(t *testing.T, ctx context.Context, db *sql.DB, store *Store) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `DELETE FROM projects WHERE id = ?`, "p1"); err != nil {
		t.Fatalf("delete project: %v", err)
	}
	got, err := store.ListProjectMemories(ctx, "p1")
	if err != nil || len(got) != 0 {
		t.Fatalf("after deletion: %v, %v; want no memories", got, err)
	}
}
