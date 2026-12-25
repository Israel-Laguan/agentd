package worker

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"agentd/internal/gateway"
	"agentd/internal/models"
	"agentd/internal/queue/planning"
	"agentd/internal/sandbox"
	"agentd/internal/stage"
	"agentd/internal/stage/intake"
)

// === Payloads Logic ===

func failurePayload(result sandbox.Result, err error) string {
	if err != nil {
		return err.Error()
	}
	return strings.TrimSpace(result.Stderr + "\n" + result.Stdout)
}

func detectionPayload(pattern, command string, result sandbox.Result) string {
	return fmt.Sprintf(
		"pattern=%s command=%q exit=%d duration=%s\n%s",
		pattern,
		command,
		result.ExitCode,
		result.Duration,
		truncate(strings.TrimSpace(result.Stderr+"\n"+result.Stdout), 1000),
	)
}

func truncate(value string, max int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	suffix := "...[truncated]"
	suffixLen := len([]rune(suffix))
	if max <= suffixLen {
		return string(runes[:max])
	}
	return string(runes[:max-suffixLen]) + suffix
}

// === Planning Logic ===

func (w *Worker) handleTaskBreakdown(ctx context.Context, task models.Task, subtasks []planning.SplitSubtask) {
	drafts := make([]models.DraftTask, 0, len(subtasks))
	for _, subtask := range subtasks {
		drafts = append(drafts, models.DraftTask{
			Title:       subtask.Title,
			Description: subtask.Description,
			Assignee:    models.TaskAssigneeSystem,
			SplitChild:  true,
			// The split contract carries no flag, so a child keeps its parent's.
			RequiresWorkspaceChange:    task.RequiresWorkspaceChange,
			RequiresWorkspaceChangeSet: task.RequiresWorkspaceChangeClassified,
		})
	}
	if len(drafts) == 0 {
		w.handleAgentFailure(ctx, task, "worker reported task too complex without subtasks")
		return
	}
	if _, _, err := blockTaskWithBreakdown(ctx, w.store, task, drafts); err != nil {
		w.Emit(ctx, task, "ERROR", err.Error())
		return
	}
	attemptOf(ctx).result = attemptBlocked
	w.Emit(ctx, task, "TASK_BREAKDOWN", fmt.Sprintf("created %d subtasks", len(drafts)))
}

// errPhasePlanAsked marks a next-phase plan that answered with a question.
var errPhasePlanAsked = errors.New("next-phase plan asked a question instead of planning")

func (w *Worker) handlePhasePlanning(ctx context.Context, task models.Task, project models.Project) {
	tasks, err := w.store.ListTasksByProject(ctx, project.ID)
	if err != nil {
		w.Emit(ctx, task, "ERROR", err.Error())
		return
	}
	intent := planning.BuildPhaseIntent(task, project, tasks)
	plan, result, err := intake.PlanInStageWithResult(gateway.WithTaskID(ctx, task.ID), w.taskCreationAgent(task, project), stage.StageTaskCreation, gateway.PurposeCreateNextPhase, w.maxTasksPerPhase, intent)
	w.RecordTaskTokenUsage(ctx, task, result.TokenUsage, result.UsageDetails)
	if err != nil {
		w.HandleGatewayError(ctx, task, err)
		return
	}
	if plan.ClarificationQuestion != "" {
		// The intent is machine-built, so nobody can answer. Retry the task with
		// the question kept in the failure payload instead of planning 0 tasks.
		w.HandleGatewayError(ctx, task, fmt.Errorf("%w: %s", errPhasePlanAsked, plan.ClarificationQuestion))
		return
	}
	// Check before appending: a rejected completion requeues this task, and
	// the retry would otherwise append the continuation tasks a second time.
	if !w.checkGoldenCriteria(ctx, task) {
		return
	}
	ctx = context.WithValue(ctx, goldenCheckedKey{}, task.ID)
	plan.Tasks = planning.RetitlePhaseContinuationTasks(plan.Tasks, planning.NextPhaseNumber(task.Title))
	created, err := w.store.AppendTasksToProject(ctx, project.ID, task.ID, plan.Tasks)
	if err != nil {
		w.Emit(ctx, task, "ERROR", err.Error())
		return
	}
	if _, err := w.updateTaskResult(ctx, task, models.TaskResult{
		Success: true,
		Payload: fmt.Sprintf("planned next phase with %d tasks", len(created)),
	}); err != nil {
		w.Emit(ctx, task, "ERROR", err.Error())
		return
	}
	w.Emit(ctx, task, "PHASE_PLANNING", fmt.Sprintf("created %d phase tasks", len(created)))
}
