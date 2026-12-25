package worker

import (
	"context"
	"fmt"

	"agentd/internal/models"
	"agentd/internal/queue/planning"
)

const breakdownDepthSanityCap = 32

// breakdownDepth returns how many split ancestors lie above taskID. Only SPLIT
// relations count: ordinary BLOCKS and DEPENDS_ON edges are not split
// generations.
func (w *Worker) breakdownDepth(ctx context.Context, taskID string) (int, error) {
	depth := 0
	current := taskID
	for depth < breakdownDepthSanityCap {
		parents, err := w.store.ListParentTasksByRelation(ctx, current, models.TaskRelationSplit)
		if err != nil {
			return 0, err
		}
		if len(parents) == 0 {
			return depth, nil
		}
		depth++
		current = parents[0].ID
	}
	return depth, fmt.Errorf("breakdown depth exceeded sanity cap %d", breakdownDepthSanityCap)
}

// rejectBreakdown hands a split that breaks a cap to a human with a healing
// handoff, which shows the agent's failure.
func (w *Worker) rejectBreakdown(ctx context.Context, task models.Task, cause, failure string) {
	w.createHealingHandoff(ctx, task, planning.HealingAction{
		Type:     planning.HealingActionHuman,
		StepName: planning.HealingStepHumanHandoff,
		Reason:   cause,
	}, failure)
}

// applyBreakdown turns subtasks into child tasks of task, within the split caps.
func (w *Worker) applyBreakdown(ctx context.Context, task models.Task, subtasks []planning.SplitSubtask, failure string) {
	if len(subtasks) == 0 {
		w.handleAgentFailure(ctx, task, "worker reported task too complex without subtasks")
		return
	}
	if w.splitMaxSubtasks > 0 && len(subtasks) > w.splitMaxSubtasks {
		cause := fmt.Sprintf("Model returned %d subtasks but at most %d are allowed per split.",
			len(subtasks), w.splitMaxSubtasks)
		w.rejectBreakdown(ctx, task, cause, failure)
		return
	}
	if w.splitMaxDepth > 0 {
		depth, err := w.breakdownDepth(ctx, task.ID)
		if err != nil {
			cause := fmt.Sprintf("Breakdown sanity check failed: %v", err)
			w.rejectBreakdown(ctx, task, cause, failure)
			return
		}
		if depth >= w.splitMaxDepth {
			cause := fmt.Sprintf("Breakdown depth %d reached limit %d; further decomposition is not supported.",
				depth, w.splitMaxDepth)
			w.rejectBreakdown(ctx, task, cause, failure)
			return
		}
	}
	w.handleTaskBreakdown(ctx, task, subtasks)
}
