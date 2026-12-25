package worker

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"agentd/internal/gateway"
	"agentd/internal/models"
	"agentd/internal/sandbox"
)

const (
	hitlDraftReviewCommentPrefix  = "agentd:hitl:draft-review\n"
	hitlReviewUsedPrefix          = "agentd:hitl:review-used:"
	hitlReviewRejectionUsedPrefix = "agentd:hitl:review-rejection-used:"
)

func isReviewConsumed(comments []models.Comment, subtaskID string) bool {
	marker := hitlReviewUsedPrefix + subtaskID
	for _, c := range comments {
		if strings.HasPrefix(c.Body, marker) {
			return true
		}
	}
	return false
}

func markReviewUsed(ctx context.Context, store models.KanbanStore, parentID, subtaskID string) error {
	return store.AddComment(ctx, models.Comment{
		TaskID: parentID,
		Author: models.CommentAuthorWorkerAgent,
		Body:   hitlReviewUsedPrefix + subtaskID,
	})
}

func isReviewRejectionConsumed(comments []models.Comment, subtaskID string) bool {
	marker := hitlReviewRejectionUsedPrefix + subtaskID
	for _, c := range comments {
		if strings.HasPrefix(c.Body, marker) {
			return true
		}
	}
	return false
}

func markReviewRejectionUsed(ctx context.Context, store models.KanbanStore, parentID, subtaskID string) error {
	return store.AddComment(ctx, models.Comment{
		TaskID: parentID,
		Author: models.CommentAuthorWorkerAgent,
		Body:   hitlReviewRejectionUsedPrefix + subtaskID,
	})
}

func markPendingReviewRejectionConsumed(ctx context.Context, store models.KanbanStore, taskID string) {
	comments, err := store.ListComments(ctx, taskID)
	if err != nil {
		slog.Warn("failed to list comments for review rejection mark", "task_id", taskID, "error", err)
		return
	}
	_, subtaskID, ok := latestFailedReviewRejection(ctx, store, taskID, comments)
	if !ok {
		return
	}
	if err := markReviewRejectionUsed(ctx, store, taskID, subtaskID); err != nil {
		slog.Warn("failed to mark review rejection as consumed", "task_id", taskID, "subtask_id", subtaskID, "error", err)
	}
}

func latestFailedReviewRejection(
	ctx context.Context,
	store models.KanbanStore,
	taskID string,
	comments []models.Comment,
) (reason string, subtaskID string, ok bool) {
	children, err := store.ListChildTasks(ctx, taskID)
	if err != nil {
		return "", "", false
	}
	review := findLatestChildByTitlePrefix(children, models.HITLSubtaskTitleReview)
	if review == nil || review.State != models.TaskStateFailed {
		return "", "", false
	}
	if isReviewRejectionConsumed(comments, review.ID) {
		return "", "", false
	}
	reason = rejectionReasonFromSubtask(ctx, store, review.ID)
	if reason == "" {
		reason = "human rejected the draft"
	}
	return reason, review.ID, true
}

func (w *Worker) PrependReviewRejectionFeedback(
	ctx context.Context,
	task models.Task,
	messages []gateway.PromptMessage,
) ([]gateway.PromptMessage, string) {
	comments, err := w.store.ListComments(ctx, task.ID)
	if err != nil {
		return messages, ""
	}
	reason, subtaskID, ok := latestFailedReviewRejection(ctx, w.store, task.ID, comments)
	if !ok {
		return messages, ""
	}
	feedback := fmt.Sprintf(
		"Human review rejected your previous draft. Feedback: %s. Revise your output accordingly.",
		reason,
	)
	return append(messages, gateway.PromptMessage{Role: "user", Content: feedback, Section: gateway.SectionComments}), subtaskID
}

func findLatestDraftReview(comments []models.Comment) (string, bool) {
	var draft string
	var found bool
	var latest time.Time
	for _, c := range comments {
		if !strings.HasPrefix(c.Body, hitlDraftReviewCommentPrefix) {
			continue
		}
		if !found || c.CreatedAt.After(latest) {
			draft = strings.TrimPrefix(c.Body, hitlDraftReviewCommentPrefix)
			latest = c.CreatedAt
			found = true
		}
	}
	return draft, found
}

func rejectionReasonFromSubtask(ctx context.Context, store models.KanbanStore, subtaskID string) string {
	comments, err := store.ListComments(ctx, subtaskID)
	if err != nil {
		return ""
	}
	for i := len(comments) - 1; i >= 0; i-- {
		c := comments[i]
		if c.Author == models.CommentAuthorUser || c.Author == models.CommentAuthorFrontdesk {
			return strings.TrimSpace(c.Body)
		}
	}
	return ""
}

func persistDraftReviewComment(ctx context.Context, store models.KanbanStore, taskID, draft string) error {
	if strings.TrimSpace(draft) == "" {
		return nil
	}
	return store.AddComment(ctx, models.Comment{
		TaskID: taskID,
		Author: models.CommentAuthorWorkerAgent,
		Body:   hitlDraftReviewCommentPrefix + draft,
	})
}

// tryFinalizeApprovedReview commits a human-approved draft when a completed
// review subtask exists and the draft has not yet been consumed.
func (w *Worker) tryFinalizeApprovedReview(ctx context.Context, task models.Task) (bool, error) {
	children, err := w.store.ListChildTasks(ctx, task.ID)
	if err != nil {
		return false, fmt.Errorf("list review subtasks: %w", err)
	}
	review := findLatestChildByTitlePrefix(children, models.HITLSubtaskTitleReview)
	if review == nil || review.State != models.TaskStateCompleted {
		return false, nil
	}
	comments, err := w.store.ListComments(ctx, task.ID)
	if err != nil {
		return false, fmt.Errorf("list task comments: %w", err)
	}
	if isReviewConsumed(comments, review.ID) {
		return false, nil
	}
	draft, _ := findLatestDraftReview(comments)
	if strings.TrimSpace(draft) == "" {
		return false, nil
	}
	fresh, err := w.store.GetTask(ctx, task.ID)
	if err != nil {
		return false, fmt.Errorf("refresh task for approved review commit: %w", err)
	}
	if fresh.RunID != task.RunID {
		return true, nil // the task's next run finalizes it (B-138)
	}
	if w.runNeedsContextInterceptor(ctx, *fresh, draft) {
		if err := markReviewUsed(ctx, w.store, task.ID, review.ID); err != nil {
			slog.Warn("failed to mark intercepted review as consumed",
				"task_id", task.ID, "subtask_id", review.ID, "error", err)
		}
		return true, nil
	}
	// A failed check consumes the review before the parent leaves RUNNING, so a
	// worker that claims it at once cannot finalize this approval again.
	var consumed bool
	var consumeErr error
	consume := func() {
		if !consumed {
			consumed, consumeErr = true, markReviewUsed(ctx, w.store, task.ID, review.ID)
		}
	}
	if !w.checkGoldenCriteria(context.WithValue(ctx, goldenSettleKey{}, consume), *fresh) {
		consume()
		return true, consumeErr
	}
	ctx = context.WithValue(ctx, goldenCheckedKey{}, task.ID)
	result := sandbox.Result{Success: true, Stdout: draft}
	if !w.commitSucceeded(ctx, *fresh, result, nil) {
		return false, nil
	}
	if err := markReviewUsed(ctx, w.store, task.ID, review.ID); err != nil {
		slog.Warn("failed to mark review as consumed",
			"task_id", task.ID, "subtask_id", review.ID, "error", err)
	}
	return true, nil
}
