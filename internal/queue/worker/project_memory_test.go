package worker

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/kanban"
	"agentd/internal/models"
	"agentd/internal/stage"

	acpsdk "github.com/coder/acp-go-sdk"
)

func openTestKanbanStore(t *testing.T, dbPath, projectsDir string) *kanban.Store {
	t.Helper()
	db, err := kanban.Open(dbPath, projectsDir)
	if err != nil {
		t.Fatalf("kanban.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return kanban.NewStore(db, projectsDir)
}

func TestRememberAppearsInNextGetContextAndRejectsInvalid(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbDir := t.TempDir()
	projectsDir := t.TempDir()
	store := openTestKanbanStore(t, filepath.Join(dbDir, "agentd.db"), projectsDir)

	project, tasks, err := store.MaterializePlan(ctx, models.DraftPlan{
		ProjectName: "mem-proj",
		Tasks:       []models.DraftTask{{Title: "first task", AgentID: "default"}},
	})
	if err != nil {
		t.Fatalf("MaterializePlan: %v", err)
	}

	a := fakeACPAgent(t, nil)
	a.Store = store
	a.ProjectID = project.ID

	res, err := runACPStage(t, a, stage.AccessWrite, false,
		fakeagent.Step{Tool: &fakeagent.Tool{Name: "remember", Args: map[string]any{"entries": []string{"1", "2", "3", "4", "5", "6"}}}},
		fakeagent.Step{Tool: &fakeagent.Tool{Name: "remember", Args: map[string]any{"entries": []string{strings.Repeat("x", 201)}}}},
		fakeagent.Step{Tool: &fakeagent.Tool{Name: "remember", Args: map[string]any{"entries": []string{"always run make check before push"}}}},
		validReport,
	)
	if err != nil || res.Outcome != stage.OutcomeCompleted {
		t.Fatalf("runACPStage = %+v, %v; want completed", res, err)
	}

	w := NewWorker(store, nil, nil, nil, nil, WorkerOptions{})
	messages, err := w.buildStageContext(ctx, tasks[0], *project, models.AgentProfile{ID: "default"})
	if err != nil {
		t.Fatalf("buildStageContext: %v", err)
	}
	pack := renderContext(messages)
	if !strings.Contains(pack, "always run make check before push") {
		t.Fatalf("next get_context pack missing remembered entry:\n%s", pack)
	}
	if !strings.Contains(pack, "<external_content source='project_memory' trusted='false'>") {
		t.Fatalf("project memory not wrapped as external content:\n%s", pack)
	}
	if strings.Contains(pack, strings.Repeat("x", 201)) {
		t.Fatalf("invalid 201-char entry leaked into context pack")
	}
}

func TestProjectMemoryStoreUnreachableFromWorkspace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbDir := t.TempDir()
	projectsDir := t.TempDir()
	dbPath := filepath.Join(dbDir, "agentd.db")
	store := openTestKanbanStore(t, dbPath, projectsDir)

	project, _, err := store.MaterializePlan(ctx, models.DraftPlan{
		ProjectName: "jail-proj",
		Tasks:       []models.DraftTask{{Title: "probe", AgentID: "default"}},
	})
	if err != nil {
		t.Fatalf("MaterializePlan: %v", err)
	}
	if dbDir == project.WorkspacePath || strings.HasPrefix(dbPath, project.WorkspacePath) {
		t.Fatalf("dbPath %q must be outside workspace %q", dbPath, project.WorkspacePath)
	}

	// Fake agent attempts to edit the SQLite DB path outside the workspace.
	a := fakeACPAgent(t, nil)
	a.Store = store
	a.ProjectID = project.ID
	res, err := runACPStage(t, a, stage.AccessWrite, false,
		fakeagent.Step{Permission: &fakeagent.Permission{
			Kind:     acpsdk.ToolKindEdit,
			Title:    "edit db",
			RawInput: map[string]any{"path": dbPath, "content": "corrupt"},
		}},
		validReport,
	)
	if err != nil || res.Outcome != stage.OutcomeCompleted {
		t.Fatalf("runACPStage = %+v, %v; want completed", res, err)
	}
	// Verify project memory store is still empty and intact.
	got, err := store.ListProjectMemories(ctx, project.ID)
	if err != nil {
		t.Fatalf("ListProjectMemories: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ListProjectMemories = %v; want empty", got)
	}
}
