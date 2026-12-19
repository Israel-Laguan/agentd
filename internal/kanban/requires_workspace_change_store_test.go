package kanban

import (
	"context"
	"testing"

	"agentd/internal/models"
)

// A plan's classification survives materialization and a read back: an omitted
// requires_workspace_change stays unclassified, an explicit false is
// classified text-only (T-076, PR 194 review).
func TestMaterializeKeepsRequiresWorkspaceChangeClassification(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	_, tasks, err := store.MaterializePlan(ctx, models.DraftPlan{ProjectName: "classified", Tasks: []models.DraftTask{
		{TempID: "omitted", Title: "omitted"},
		{TempID: "false", Title: "false", RequiresWorkspaceChangeSet: true},
		{TempID: "true", Title: "true", RequiresWorkspaceChange: true, RequiresWorkspaceChangeSet: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][2]bool{"omitted": {false, false}, "false": {false, true}, "true": {true, true}}
	for _, created := range tasks {
		got, err := store.GetTask(ctx, created.ID)
		if err != nil {
			t.Fatal(err)
		}
		w := want[got.Title]
		if got.RequiresWorkspaceChange != w[0] || got.RequiresWorkspaceChangeClassified != w[1] {
			t.Errorf("%s: requires=%v classified=%v, want %v/%v", got.Title,
				got.RequiresWorkspaceChange, got.RequiresWorkspaceChangeClassified, w[0], w[1])
		}
	}
}
