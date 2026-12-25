package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"agentd/internal/gateway"
	"agentd/internal/models"
	"agentd/internal/queue/planning"
	"agentd/internal/stage"
)

// handleHealingSplit breaks a task that keeps failing into subtasks, or hands
// it to a human when the split stage cannot. failure is the agent's last error:
// the split stage and the human both see it (B-137).
func (w *Worker) handleHealingSplit(ctx context.Context, task models.Task, project models.Project, profile models.AgentProfile, failure string) {
	w.Emit(ctx, task, "HEALING_SPLIT", fmt.Sprintf("attempt=%d step=%s", task.RetryCount, planning.HealingStepSplitTask))
	result, err := w.splitTask(ctx, task, project, profile, failure)
	if errors.Is(err, stage.ErrNeedsHuman) {
		// The split stage's question is with a person; the task is blocked on it.
		return
	}
	if err != nil {
		w.createHealingHandoff(ctx, task, planning.HealingAction{
			Type:     planning.HealingActionHuman,
			StepName: planning.HealingStepHumanHandoff,
			Reason:   "failed to ask model for task breakdown: " + err.Error(),
		}, failure)
		return
	}
	if len(result.Subtasks) == 0 {
		w.createHealingHandoff(ctx, task, planning.HealingAction{
			Type:     planning.HealingActionHuman,
			StepName: planning.HealingStepHumanHandoff,
			Reason:   "the split stage returned no subtasks",
		}, failure)
		return
	}
	w.applyBreakdown(ctx, task, result.Subtasks, failure)
}

// splitTask is the split stage's one model call. Its context and contract come
// from planning; the worker adds memories and failure feedback.
func (w *Worker) splitTask(ctx context.Context, task models.Task, project models.Project, profile models.AgentProfile, failure string) (planning.SplitResult, error) {
	messages := planning.SplitMessages(task, truncate(failure, 1500))
	messages = w.appendMemoryLessons(ctx, task.Title+" "+task.Description, task.ProjectID, project.UserID, messages)
	messages = w.appendProjectMemory(ctx, task.ProjectID, messages)
	messages, _ = w.PrependReviewRejectionFeedback(ctx, task, messages)
	messages = w.PrependSandboxViolationFeedback(ctx, task, messages)
	res, err := w.taskCreationAgent(task, project).Call(gateway.WithTaskID(ctx, task.ID), stage.StageRequest{
		Stage:       stage.StageTaskCreation,
		Purpose:     gateway.PurposeCreateSplitTask,
		Context:     messages,
		Contract:    stage.NewContract[planning.SplitResult](),
		Temperature: profile.Temperature,
		AgentID:     task.AgentID,
		Provider:    profile.Provider,
		Model:       profile.Model,
		MaxTokens:   profile.MaxTokens,
		Attrs:       taskRouteAttrs(task),
	})
	w.RecordTaskTokenUsage(ctx, task, res.TokenUsage, res.UsageDetails)
	if err != nil {
		return planning.SplitResult{}, err
	}
	if res.Outcome == stage.OutcomeNeedsHuman {
		return planning.SplitResult{}, handOffNeedsHuman(ctx, w.AskHuman, task, gateway.PurposeCreateSplitTask, res.Output)
	}
	var result planning.SplitResult
	if err := json.Unmarshal(res.Output, &result); err != nil {
		return planning.SplitResult{}, fmt.Errorf("%w: %v", models.ErrInvalidJSONResponse, err)
	}
	w.RecordProviderSuccess(ctx, task)
	return result, nil
}
