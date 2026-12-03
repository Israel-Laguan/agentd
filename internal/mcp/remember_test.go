package mcp

import (
	"context"
	"strings"
	"testing"

	"agentd/internal/testutil"
)

func TestRememberValidation(t *testing.T) {
	t.Parallel()
	_, cs := newTestSession(t, testutil.NewFakeStore(), "p1")

	if _, isErr := callTool(t, cs, "remember", map[string]any{"entries": []string{}}); !isErr {
		t.Fatal("remember with 0 entries was accepted")
	}
	if _, isErr := callTool(t, cs, "remember", map[string]any{
		"entries": []string{"a", "b", "c", "d", "e", "f"},
	}); !isErr {
		t.Fatal("remember with 6 entries was accepted")
	}
	if _, isErr := callTool(t, cs, "remember", map[string]any{
		"entries": []string{strings.Repeat("x", 201)},
	}); !isErr {
		t.Fatal("remember with 201-character entry was accepted")
	}
	if _, isErr := callTool(t, cs, "remember", map[string]any{
		"entries": []string{"line1\nline2"},
	}); !isErr {
		t.Fatal("remember with multi-line entry was accepted")
	}
	if text, isErr := callTool(t, cs, "remember", map[string]any{
		"entries": []string{"use go test ./... before committing"},
	}); isErr {
		t.Fatalf("remember with valid entry failed: %s", text)
	}
}

func TestRememberEnforces4000CharCapFIFO(t *testing.T) {
	t.Parallel()
	store := testutil.NewFakeStore()
	_, cs := newTestSession(t, store, "p1")

	// 25 entries of 200 chars = 5,000 chars -> oldest entries must drop whole to stay <= 4,000 chars.
	for batch := 0; batch < 5; batch++ {
		entries := make([]string, 5)
		for i := range entries {
			prefix := string(rune('A'+batch)) + string(rune('0'+i)) + ":"
			entries[i] = prefix + strings.Repeat("z", 200-len(prefix))
		}
		if text, isErr := callTool(t, cs, "remember", map[string]any{"entries": entries}); isErr {
			t.Fatalf("batch %d failed: %s", batch, text)
		}
	}

	got, err := store.ListProjectMemories(context.Background(), "p1")
	if err != nil {
		t.Fatalf("ListProjectMemories: %v", err)
	}
	if len(got) == 0 || len(got) >= 25 {
		t.Fatalf("kept %d entries; want oldest entries dropped under 4000-char cap", len(got))
	}
	total := 0
	for _, e := range got {
		total += len(e) + 1
	}
	if total > 4000 {
		t.Fatalf("total chars = %d; want <= 4000", total)
	}
	// Oldest batch (A0:) must be gone; newest (E4:) must remain.
	if strings.HasPrefix(got[0], "A0:") {
		t.Fatalf("oldest entry %q was not dropped", got[0][:10])
	}
	if !strings.HasPrefix(got[len(got)-1], "E4:") {
		t.Fatalf("newest entry = %q; want prefix E4:", got[len(got)-1][:10])
	}
}
