package kanban

import (
	"context"
	"errors"
	"testing"

	"agentd/internal/models"
)

func userComment(t *testing.T, store *Store, taskID string) {
	t.Helper()
	if err := store.AddComment(context.Background(), models.Comment{TaskID: taskID, Author: models.CommentAuthorUser, Body: "Print JSON"}); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
}

// B-122: the subtask says "add a comment and mark it COMPLETED". The comment is
// the answer, not a change request, and the completion resumes the parent.
func TestAHumanDecisionIsAnsweredAsItsSubtaskSays(t *testing.T) {
	for _, title := range []string{
		models.HITLSubtaskTitleClarification + "which format?",
		models.HITLSubtaskTitleReview + " draft output pending approval",
		models.HITLSubtaskTitleApproveTool + "bash",
	} {
		t.Run(title, func(t *testing.T) {
			store, ctx := newTestStore(t), context.Background()
			_, tasks, err := store.MaterializePlan(ctx, models.DraftPlan{ProjectName: "ask", Tasks: []models.DraftTask{{Title: "Format"}}})
			if err != nil {
				t.Fatal(err)
			}
			_, children, err := store.BlockTaskWithSubtasks(ctx, tasks[0].ID, tasks[0].UpdatedAt, []models.DraftTask{{Title: title, Assignee: models.TaskAssigneeHuman}})
			if err != nil {
				t.Fatal(err)
			}
			id := children[0].ID
			userComment(t, store, id)
			child, err := store.GetTask(ctx, id)
			if err != nil || child.State != models.TaskStateReady || child.Assignee != models.TaskAssigneeHuman {
				t.Fatalf("after the answer: %+v, %v; want READY for the human", child, err)
			}
			requireUnprocessedComments(t, store, ctx, 0)
			done := models.TaskStateCompleted
			if _, err := store.UpdateTaskPatch(ctx, id, child.UpdatedAt, &done, nil); err != nil {
				t.Fatalf("complete the answered subtask: %v", err)
			}
			if parent, err := store.GetTask(ctx, tasks[0].ID); err != nil || parent.State != models.TaskStateReady {
				t.Fatalf("parent = %+v, %v; want READY", parent, err)
			}
			userComment(t, store, id) // an afterthought plans nothing either
			requireUnprocessedComments(t, store, ctx, 0)
			if comments, err := store.ListComments(ctx, id); err != nil || len(comments) != 2 {
				t.Fatalf("comments = %d, %v; want both kept", len(comments), err)
			}
		})
	}
}

// A planned task is no human decision, whatever its title.
func TestAPlannedTaskWithADecisionTitleKeepsTheUsualRules(t *testing.T) {
	store, ctx := newTestStore(t), context.Background()
	_, tasks, err := store.MaterializePlan(ctx, models.DraftPlan{ProjectName: "plain", Tasks: []models.DraftTask{{Title: models.HITLSubtaskTitleReview + " the README"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateTaskState(ctx, tasks[0].ID, tasks[0].UpdatedAt, models.TaskStateCompleted); !errors.Is(err, models.ErrInvalidStateTransition) {
		t.Fatalf("READY -> COMPLETED: %v; want ErrInvalidStateTransition", err)
	}
	userComment(t, store, tasks[0].ID)
	requireUnprocessedComments(t, store, ctx, 1)
}
