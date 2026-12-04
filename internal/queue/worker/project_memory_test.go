package worker

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"agentd/internal/agent/acp"
	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/gateway"
	"agentd/internal/models"
	"agentd/internal/stage"
	"agentd/internal/testutil"

	acpsdk "github.com/coder/acp-go-sdk"
)

func TestRememberAppearsInNextGetContextAndRejectsInvalid(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := testutil.NewFakeStore()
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
	builtin, err := w.AssembleAgenticSystemPrompt(ctx, tasks[0], *project, models.AgentProfile{ID: "default"})
	if err != nil {
		t.Fatalf("AssembleAgenticSystemPrompt: %v", err)
	}
	reset := w.AssembleAgenticSystemPromptWithUserContent(ctx, tasks[0], *project, models.AgentProfile{ID: "default"}, "new anchor")
	for name, messages := range map[string][]gateway.PromptMessage{"builtin": builtin, "topic drift": reset} {
		content := renderContext(messages)
		if !strings.Contains(content, "<external_content source='project_memory' trusted='false'>") || !strings.Contains(content, "always run make check before push") {
			t.Errorf("%s prompt missing wrapped memory: %s", name, content)
		}
	}
}

func TestProjectMemoryStoreUnreachableFromWorkspace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := testutil.NewFakeStore()
	dbDir := t.TempDir()
	dbPath := filepath.Join(dbDir, "agentd.db")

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
	permissions := make(chan acp.Permission, 1)
	a := fakeACPAgent(t, func(_ context.Context, p acp.Permission) (acp.Verdict, error) {
		permissions <- p
		return acp.Verdict{Allow: false, Reason: "outside workspace"}, nil
	})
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
	if !strings.Contains(res.Progress, "permission: reject_once") {
		t.Fatalf("permission response = %q; want rejection", res.Progress)
	}
	select {
	case p := <-permissions:
		if p.Tool != "write" || !strings.Contains(p.Args, dbPath) {
			t.Fatalf("permission = %+v; want write to %s", p, dbPath)
		}
	default:
		t.Fatal("edit did not reach the denying permission check")
	}
}
