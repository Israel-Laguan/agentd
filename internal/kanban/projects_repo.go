package kanban

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentd/internal/kanban/domain"
	"agentd/internal/models"
)

func (s *Store) MaterializePlan(ctx context.Context, plan models.DraftPlan) (*models.Project, []models.Task, error) {
	normalized, err := prepareDraftPlan(plan)
	if err != nil {
		return nil, nil, err
	}
	if err := s.validateDraftAgentIDs(ctx, normalized); err != nil {
		return nil, nil, err
	}

	type result struct {
		project *models.Project
		tasks   []models.Task
	}
	r, err := retryOnBusy(ctx, func(ctx context.Context) (result, error) {
		tx, err := beginImmediate(ctx, s.db)
		if err != nil {
			return result{}, fmt.Errorf("begin materialize plan: %w", err)
		}
		defer func() { _ = tx.Rollback() }()

		now := utcNow()
		project, err := s.newProject(normalized, now)
		if err != nil {
			return result{}, err
		}
		taskIDs := newTaskIDs(normalized.Tasks)
		if err := insertProject(ctx, tx, project); err != nil {
			return result{}, err
		}
		tasks, err := insertTasks(ctx, tx, normalized, project.ID, taskIDs, now)
		if err != nil {
			return result{}, err
		}
		if err := insertRelations(ctx, tx, normalized, taskIDs); err != nil {
			return result{}, err
		}
		if err := tx.Commit(); err != nil {
			return result{}, fmt.Errorf("commit materialize plan: %w", err)
		}
		return result{project, tasks}, nil
	})
	if err != nil {
		return nil, nil, err
	}
	_, _ = s.notifyTasks(r.tasks, nil)
	return r.project, r.tasks, nil
}

func (s *Store) GetProject(ctx context.Context, id string) (*models.Project, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, original_input, workspace_path, status, user_id, started_empty, created_at, updated_at
		FROM projects WHERE id = ?`, id)
	return scanProject(row)
}

func (s *Store) ListProjects(ctx context.Context) ([]models.Project, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, original_input, workspace_path, status, user_id, started_empty, created_at, updated_at
		FROM projects ORDER BY created_at`)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanProjects(rows)
}

// validateDraftAgentIDs verifies that every non-default agent_id referenced
// in the draft plan corresponds to an existing agent profile.
func (s *Store) validateDraftAgentIDs(ctx context.Context, plan models.DraftPlan) error {
	return s.validateTaskAgentIDs(ctx, plan.Tasks)
}

// validateTaskAgentIDs verifies that every non-default agent_id in the
// given drafts corresponds to an existing agent profile. Shared by
// MaterializePlan, BlockTaskWithSubtasks, AppendTasksToProject, and EnsureProjectTask.
func (s *Store) validateTaskAgentIDs(ctx context.Context, drafts []models.DraftTask) error {
	seen := make(map[string]struct{})
	for _, draft := range drafts {
		id := resolveAgentID(draft.AgentID)
		if id == defaultAgentID {
			continue
		}
		if _, checked := seen[id]; checked {
			continue
		}
		if _, err := s.GetAgentProfile(ctx, id); err != nil {
			return fmt.Errorf("task %q: agent_id %q: %w", draft.ID(), id, err)
		}
		seen[id] = struct{}{}
	}
	return nil
}

func prepareDraftPlan(plan models.DraftPlan) (models.DraftPlan, error) {
	normalized, err := domain.NormalizeDraftPlan(plan)
	if err != nil {
		return models.DraftPlan{}, err
	}
	// Validate the normalized plan so file-dependency inference
	// (ensureFileDependencies) adds the producer-to-consumer edges the
	// planner may have omitted: without them a consumer reading a file a
	// producer writes is inserted without the relation and can go READY
	// before the producer completes. Normalization runs first so
	// dependencies referencing generated IDs (e.g. task-1 for an ID-less
	// first task) resolve. Validate's errors predate the
	// ErrInvalidDraftPlan convention, so wrap them to keep the API's 400
	// mapping for bad plans.
	if err := normalized.Validate(); err != nil {
		return models.DraftPlan{}, fmt.Errorf("%w: %v", models.ErrInvalidDraftPlan, err)
	}
	if err := domain.ValidateDAG(normalized); err != nil {
		return models.DraftPlan{}, err
	}
	return normalized, nil
}

func (s *Store) newProject(plan models.DraftPlan, now time.Time) (*models.Project, error) {
	if s.projectsDir == "" {
		return nil, fmt.Errorf("projects_dir must not be empty")
	}
	root, err := filepath.Abs(filepath.Clean(s.projectsDir))
	if err != nil {
		return nil, fmt.Errorf("resolve projects_dir: %w", err)
	}
	projectID := uuid.NewString()
	return &models.Project{
		BaseEntity:    models.BaseEntity{ID: projectID, CreatedAt: now, UpdatedAt: now},
		Name:          strings.TrimSpace(plan.ProjectName),
		OriginalInput: strings.TrimSpace(plan.Description),
		WorkspacePath: filepath.Join(root, projectID),
		Status:        models.ProjectStatusActive,
		UserID:        strings.TrimSpace(plan.UserID),
		StartedEmpty:  plan.StartEmptyWorkspace && strings.TrimSpace(plan.SourcePath) == "",
	}, nil
}

// ClearProjectStartedEmpty records that a project materialized with an empty
// workspace has since been populated by hand, so its content is no longer known to
// be a leftover and recovery.clean_workspace_on_recover must not empty it.
//
// The bit is only ever cleared, never set: materialization is the only moment that
// can attest a workspace started empty.
func (s *Store) ClearProjectStartedEmpty(ctx context.Context, projectID string) error {
	return retryOnBusyNoResult(ctx, func(ctx context.Context) error {
		_, err := s.db.ExecContext(ctx, `
			UPDATE projects
			SET started_empty = 0
			WHERE id = ?`, projectID)
		if err != nil {
			return fmt.Errorf("clear projects.started_empty: %w", err)
		}
		return nil
	})
}

func newTaskIDs(tasks []models.DraftTask) map[string]string {
	taskIDs := make(map[string]string, len(tasks))
	for _, task := range tasks {
		taskIDs[task.ID()] = uuid.NewString()
	}
	return taskIDs
}

func insertProject(ctx context.Context, tx sqlExecutor, project *models.Project) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO projects (id, name, original_input, workspace_path, status, user_id, started_empty, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		project.ID, project.Name, project.OriginalInput, project.WorkspacePath, project.Status,
		project.UserID, project.StartedEmpty,
		formatTime(project.CreatedAt), formatTime(project.UpdatedAt))
	if err != nil {
		return fmt.Errorf("insert project: %w", err)
	}
	return nil
}

func insertTasks(
	ctx context.Context,
	tx sqlExecutor,
	plan models.DraftPlan,
	projectID string,
	taskIDs map[string]string,
	now time.Time,
) ([]models.Task, error) {
	tasks := make([]models.Task, 0, len(plan.Tasks))
	for _, draft := range plan.Tasks {
		draftID := draft.ID()
		task := newTask(draft, projectID, taskIDs[draftID], now, plan.WorkspacePending)
		if err := insertTask(ctx, tx, draftID, task); err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, nil
}

func newTask(draft models.DraftTask, projectID, taskID string, now time.Time, workspacePending bool) models.Task {
	state := models.TaskStateReady
	if len(draft.DependsOn) > 0 || workspacePending {
		state = models.TaskStatePending
	}
	return models.Task{
		BaseEntity:                        models.BaseEntity{ID: taskID, CreatedAt: now, UpdatedAt: now},
		ProjectID:                         projectID,
		AgentID:                           resolveAgentID(draft.AgentID),
		Title:                             strings.TrimSpace(draft.Title),
		Description:                       strings.TrimSpace(draft.Description),
		State:                             state,
		Assignee:                          draft.Assignee,
		SuccessCriteria:                   append([]string(nil), draft.SuccessCriteria...),
		GoldenCriteria:                    append([]models.GoldenCriterion(nil), draft.GoldenCriteria...),
		RequiresWorkspaceChange:           draft.RequiresWorkspaceChange,
		RequiresWorkspaceChangeClassified: draft.RequiresWorkspaceChangeSet,
	}
}
