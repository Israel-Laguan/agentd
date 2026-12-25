package services_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentd/internal/models"
	"agentd/internal/sandbox"
	"agentd/internal/services"
	"agentd/internal/testutil"
)

type stubWorkspace struct {
	path string
	err  error
}

func (s *stubWorkspace) EnsureProjectDir(_ context.Context, projectID string) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	if s.path != "" {
		return s.path, nil
	}
	return filepath.Join("/workspaces", projectID), nil
}

func (s *stubWorkspace) ProjectDir(projectID string) string { return "/tmp/" + projectID }

func (s *stubWorkspace) SecureDelete(context.Context, string) error { return nil }

func (s *stubWorkspace) StageSeed(context.Context, string) (sandbox.StagedSeed, error) {
	return stubStagedSeed{}, nil
}

type stubStagedSeed struct{}

func (stubStagedSeed) Promote(context.Context, string) error { return nil }
func (stubStagedSeed) Discard()                              {}

func (s *stubWorkspace) IsWorkspacePopulated(context.Context, string) (bool, error) { return true, nil }

func TestProjectServiceMaterializeWorkspaceError(t *testing.T) {
	store := testutil.NewFakeStore()
	ws := &stubWorkspace{err: errors.New("disk full")}
	svc := services.NewProjectService(store, ws)

	plan := models.DraftPlan{ProjectName: "X", Description: "d", Tasks: nil}
	_, _, err := svc.MaterializePlan(context.Background(), plan)
	if err == nil || err.Error() != "disk full" {
		t.Fatalf("MaterializePlan: %v", err)
	}
}

func TestProjectServiceMaterializeStartEmptyWorkspaceUnlocksRootsOnly(t *testing.T) {
	store := testutil.NewFakeStore()
	wsRoot := t.TempDir()
	store.SetProjectsDir(wsRoot)
	svc := services.NewProjectService(store, &sandbox.FSWorkspaceManager{Root: wsRoot})

	_, tasks, err := svc.MaterializePlan(context.Background(), models.DraftPlan{
		ProjectName:         "empty",
		StartEmptyWorkspace: true,
		Tasks: []models.DraftTask{
			{TempID: "root-a", Title: "Root A"},
			{TempID: "root-b", Title: "Root B"},
			{TempID: "dependent", Title: "Dependent", DependsOn: []string{"root-a"}},
		},
	})
	if err != nil {
		t.Fatalf("MaterializePlan: %v", err)
	}
	states := map[string]models.TaskState{}
	for _, task := range tasks {
		states[task.Title] = task.State
	}
	if states["Root A"] != models.TaskStateReady || states["Root B"] != models.TaskStateReady {
		t.Fatalf("root states = %v, want READY", states)
	}
	if states["Dependent"] != models.TaskStatePending {
		t.Fatalf("dependent state = %q, want PENDING", states["Dependent"])
	}
}

func TestProjectServiceMaterializeSetsWorkspacePath(t *testing.T) {
	store := testutil.NewFakeStore()
	store.SetProjectsDir("/workspaces")
	ws := &stubWorkspace{}
	svc := services.NewProjectService(store, ws)

	plan := models.DraftPlan{ProjectName: "Demo", Description: "desc", Tasks: []models.DraftTask{{Title: "T1"}}}
	project, tasks, err := svc.MaterializePlan(context.Background(), plan)
	if err != nil {
		t.Fatalf("MaterializePlan: %v", err)
	}
	if !filepath.IsAbs(project.WorkspacePath) || !strings.HasPrefix(project.WorkspacePath, "/workspaces"+string(filepath.Separator)) {
		t.Fatalf("WorkspacePath = %q", project.WorkspacePath)
	}
	if len(tasks) != 1 {
		t.Fatalf("tasks len = %d", len(tasks))
	}
	// Without source_path, tasks start PENDING (workspace not ready)
	if tasks[0].State != models.TaskStatePending {
		t.Fatalf("task state = %q, want PENDING", tasks[0].State)
	}
}

// claimableWorkspace counts the tasks a dispatcher could claim while the
// project's directory is still being made.
type claimableWorkspace struct {
	stubWorkspace
	store   models.KanbanStore
	claimed int
}

func (w *claimableWorkspace) EnsureProjectDir(ctx context.Context, projectID string) (string, error) {
	tasks, err := w.store.ClaimNextReadyTasks(ctx, 10)
	w.claimed = len(tasks)
	if err != nil {
		return "", err
	}
	return w.stubWorkspace.EnsureProjectDir(ctx, projectID)
}

// T-089: a ready task starts at once, so it must not be ready before its
// workspace exists.
func TestProjectServiceUnlocksTasksAfterTheWorkspaceExists(t *testing.T) {
	store := testutil.NewFakeStore()
	store.SetProjectsDir("/workspaces")
	ws := &claimableWorkspace{store: store}
	_, tasks, err := services.NewProjectService(store, ws).MaterializePlan(context.Background(), models.DraftPlan{
		ProjectName: "empty", StartEmptyWorkspace: true, Tasks: []models.DraftTask{{Title: "A"}}})
	if err != nil {
		t.Fatal(err)
	}
	if ws.claimed != 0 {
		t.Fatalf("%d tasks were claimable before the workspace existed", ws.claimed)
	}
	if tasks[0].State != models.TaskStateReady {
		t.Fatalf("state = %s, want READY", tasks[0].State)
	}
}

// A start_empty_workspace project whose directory could not be made keeps its
// tasks PENDING. Marking it ready makes the directory and unlocks them.
func TestWorkspaceReadyResumesAFailedEmptyStart(t *testing.T) {
	ctx := context.Background()
	store := testutil.NewFakeStore()
	root := t.TempDir()
	store.SetProjectsDir(root)
	plan := models.DraftPlan{ProjectName: "empty", StartEmptyWorkspace: true, Tasks: []models.DraftTask{{Title: "A"}}}
	if _, _, err := services.NewProjectService(store, &stubWorkspace{err: errors.New("disk full")}).MaterializePlan(ctx, plan); err == nil {
		t.Fatal("MaterializePlan = nil, want the workspace error")
	}
	projects, err := store.ListProjects(ctx)
	if err != nil || len(projects) != 1 {
		t.Fatalf("projects = %v, %v", projects, err)
	}
	ready, err := services.NewProjectService(store, &sandbox.FSWorkspaceManager{Root: root}).MarkWorkspaceReady(ctx, projects[0].ID)
	if err != nil || len(ready) != 1 {
		t.Fatalf("MarkWorkspaceReady = %v, %v; want the task unlocked", ready, err)
	}
	if info, err := os.Stat(projects[0].WorkspacePath); err != nil || !info.IsDir() {
		t.Fatalf("workspace = %v, %v; want a directory", info, err)
	}
	if got, err := store.GetProject(ctx, projects[0].ID); err != nil || !got.StartedEmpty {
		t.Fatalf("project = %+v, %v; want it still marked as started empty", got, err)
	}
}

// seededLate is a workspace a person puts a file into just before agentd makes it.
type seededLate struct{ *sandbox.FSWorkspaceManager }

func (w seededLate) EnsureProjectDir(ctx context.Context, projectID string) (string, error) {
	dir, err := w.FSWorkspaceManager.EnsureProjectDir(ctx, projectID)
	if err != nil {
		return "", err
	}
	return dir, os.WriteFile(filepath.Join(dir, "mine.txt"), []byte("keep"), 0o600)
}

// Recovery may empty the workspace of a project that is marked as started empty,
// so the mark must go when a person's content turns up during the call.
func TestWorkspaceReadyKeepsContentThatArrivesLate(t *testing.T) {
	ctx := context.Background()
	store := testutil.NewFakeStore()
	root := t.TempDir()
	store.SetProjectsDir(root)
	project, _, err := store.MaterializePlan(ctx, models.DraftPlan{ProjectName: "late", StartEmptyWorkspace: true, Tasks: []models.DraftTask{{Title: "A"}}})
	if err != nil {
		t.Fatal(err)
	}
	ws := seededLate{&sandbox.FSWorkspaceManager{Root: root}}
	if _, err := services.NewProjectService(store, ws).MarkWorkspaceReady(ctx, project.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := store.GetProject(ctx, project.ID); err != nil || got.StartedEmpty {
		t.Fatalf("project = %+v, %v; want it no longer marked as started empty", got, err)
	}
}
