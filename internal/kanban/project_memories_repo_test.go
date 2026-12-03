package kanban

import (
	"context"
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
}
