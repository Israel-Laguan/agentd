package worker

import (
	"context"
	"log/slog"

	agenthooks "agentd/internal/agent/hooks"
	"agentd/internal/capability"
	"agentd/internal/config"
	"agentd/internal/gateway"
	agentmcp "agentd/internal/mcp"
	"agentd/internal/models"
	"agentd/internal/queue/planning"
)

// BatchKey identifies tasks that share project and agent context.
type BatchKey struct {
	ProjectID string
	AgentID   string
}

// TaskBatch is a group of tasks processed in one LLM call.
type TaskBatch struct {
	Key     BatchKey
	Project models.Project
	Profile models.AgentProfile
	Tasks   []models.Task
}

// TaskBatcher groups claimed tasks into same-context batches.
type TaskBatcher struct {
	cfg          config.BatchingConfig
	worker       *Worker
	manifest     *planning.ToolManifest
	capabilities *capability.Registry
}

// NewTaskBatcher returns a batcher wired to the worker for eligibility checks.
func NewTaskBatcher(cfg config.BatchingConfig, w *Worker) *TaskBatcher {
	return &TaskBatcher{cfg: cfg, worker: w}
}

// Group partitions claimed tasks into batches. When batching is disabled, each task is its own batch.
func (b *TaskBatcher) Group(ctx context.Context, claimed []models.Task) []TaskBatch {
	if b == nil || b.worker == nil || !b.cfg.Enabled || len(claimed) == 0 {
		return SingletonBatches(claimed)
	}

	partitions := make(map[BatchKey][]models.Task)
	order := make([]BatchKey, 0)
	for _, task := range claimed {
		key := BatchKey{ProjectID: task.ProjectID, AgentID: task.AgentID}
		if _, ok := partitions[key]; !ok {
			order = append(order, key)
		}
		partitions[key] = append(partitions[key], task)
	}

	var out []TaskBatch
	for _, key := range order {
		out = append(out, b.groupPartition(ctx, key, partitions[key])...)
	}
	return out
}

func (b *TaskBatcher) groupPartition(ctx context.Context, key BatchKey, tasks []models.Task) []TaskBatch {
	var batches []TaskBatch
	var pending []models.Task

	flush := func() {
		if len(pending) == 0 {
			return
		}
		batches = append(batches, b.buildBatch(ctx, key, pending))
		pending = nil
	}

	for _, task := range tasks {
		if !b.worker.isTaskBatchable(ctx, task) {
			flush()
			batches = append(batches, b.singletonBatch(ctx, key, task))
			continue
		}
		if len(pending) >= b.cfg.MaxBatchSize || !b.independentWith(pending, task) {
			flush()
		}
		pending = append(pending, task)
	}
	flush()
	return batches
}

func (b *TaskBatcher) buildBatch(ctx context.Context, key BatchKey, tasks []models.Task) TaskBatch {
	project, profile, _ := b.worker.loadContext(ctx, tasks[0])
	if project == nil {
		project = &models.Project{BaseEntity: models.BaseEntity{ID: key.ProjectID}}
	}
	if profile == nil {
		profile = &models.AgentProfile{ID: key.AgentID}
	}
	return TaskBatch{
		Key:     key,
		Project: *project,
		Profile: *profile,
		Tasks:   append([]models.Task(nil), tasks...),
	}
}

func (b *TaskBatcher) singletonBatch(ctx context.Context, key BatchKey, task models.Task) TaskBatch {
	batch := b.buildBatch(ctx, key, []models.Task{task})
	return batch
}

// SingletonBatches returns one batch per task (no LLM batching).
func SingletonBatches(tasks []models.Task) []TaskBatch {
	out := make([]TaskBatch, 0, len(tasks))
	for _, task := range tasks {
		out = append(out, TaskBatch{
			Key:   BatchKey{ProjectID: task.ProjectID, AgentID: task.AgentID},
			Tasks: []models.Task{task},
		})
	}
	return out
}

func (b *TaskBatcher) independentWith(batch []models.Task, task models.Task) bool {
	if len(batch) == 0 {
		return true
	}
	ids := make(map[string]struct{}, len(batch)+1)
	for _, t := range batch {
		ids[t.ID] = struct{}{}
	}
	for _, dep := range task.DependsOn {
		if _, ok := ids[dep]; ok {
			return false
		}
	}
	for _, t := range batch {
		for _, dep := range t.DependsOn {
			if dep == task.ID {
				return false
			}
		}
	}
	return true
}

func (w *Worker) isTaskBatchable(ctx context.Context, task models.Task) bool {
	if planning.IsPhasePlanningTask(task.Title) {
		return false
	}
	// An ACP task runs a whole external agent, which can take minutes. A shared
	// batch runs its tasks serially under one task_deadline, so one slow task
	// would spend the deadline and cancel the tasks behind it. Keep each ACP task
	// in its own batch, which dispatch runs with its own deadline.
	if _, _, ok := w.acpRoute(gateway.PurposeExecTurn, task.AgentID, gateway.AttrsForTask(task.RequiresWorkspaceChange)); ok {
		return false
	}
	project, profile, err := w.loadContext(ctx, task)
	if err != nil {
		return false
	}
	if profile.RequireReview {
		return false
	}
	if profile.AgenticMode {
		return !w.requiresAgenticTools(ctx, task, *project, *profile)
	}
	return true
}

func (w *Worker) requiresAgenticTools(
	ctx context.Context,
	task models.Task,
	project models.Project,
	profile models.AgentProfile,
) bool {
	tools := []gateway.ToolDefinition{
		{Name: agenthooks.ToolNameBash}, {Name: agenthooks.ToolNameRead}, {Name: agenthooks.ToolNameWrite},
		{Name: agenthooks.ToolNameDelegate}, {Name: agenthooks.ToolNameDelegateParallel}, {Name: agentmcp.ToolNameAskHuman},
	}
	var index map[string]string
	if w.batcher != nil && w.batcher.capabilities != nil {
		extra, toolIndex, err := w.batcher.capabilities.GetToolsAndAdapterIndex(ctx)
		if err != nil {
			slog.Warn("failed to get capability tools for batch eligibility", "error", err)
		} else {
			tools = append(tools, extra...)
			index = toolIndex
		}
	}
	allowed := agenthooks.ProfileAllowlist(profile.AllowedTools)
	if allowed != nil {
		tools, index = planning.FilterToolsByNames(tools, index, allowed)
	}
	if w.batcher != nil && w.batcher.manifest != nil {
		tools, _ = w.batcher.manifest.Filter(tools, index, task, profile)
	}
	// A batch has no loop to suspend, so ask_human alone does not take a task
	// out of the batch path.
	for _, tool := range tools {
		if tool.Name != agentmcp.ToolNameAskHuman {
			return true
		}
	}
	return false
}

// GroupClaimed is the dispatch entry point for batch grouping.
func (w *Worker) GroupClaimed(ctx context.Context, tasks []models.Task) []TaskBatch {
	if w.batcher == nil {
		return SingletonBatches(tasks)
	}
	return w.batcher.Group(ctx, tasks)
}
