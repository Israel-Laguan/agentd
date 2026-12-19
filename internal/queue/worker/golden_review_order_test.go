package worker

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentd/internal/models"
	"agentd/internal/testutil"
)

// readyAudit records, when the parent goes back to READY, whether its approved
// review was already consumed: READY lets another worker claim it at once.
type readyAudit struct {
	*testutil.FakeKanbanStore
	parentID, reviewID string
	consumedAtReady    []bool
}

func (s *readyAudit) UpdateTaskState(ctx context.Context, id string, expected time.Time, next models.TaskState) (*models.Task, error) {
	if id == s.parentID && next == models.TaskStateReady {
		comments, _ := s.FakeKanbanStore.ListComments(ctx, id)
		s.consumedAtReady = append(s.consumedAtReady, isReviewConsumed(comments, s.reviewID))
	}
	return s.FakeKanbanStore.UpdateTaskState(ctx, id, expected, next)
}

// T-076 (PR 190 review): a failed golden check on an approved draft consumes
// the review before the requeue, so a worker that claims the parent at once
// cannot finalize the same approval again.
func TestRejectedGoldenReviewIsConsumedBeforeRequeue(t *testing.T) {
	ctx := context.Background()
	w, store, task, project, profile, _ := goldenFixture(t)
	profile.RequireReview = true
	w.gateway = &batchTrackingGateway{}
	w.stageAgent = &stageRecorder{output: `{"needs_clarification":false}`}
	if err := os.WriteFile(filepath.Join(project.WorkspacePath, "proof"), []byte("verified"), 0644); err != nil {
		t.Fatal(err)
	}
	w.dispatchProcess(ctx, task, project, profile)
	completeReviewSubtask(t, store, ctx, task.ID)
	queued := requeueParentTask(t, store, ctx, task.ID)
	if err := os.Remove(filepath.Join(project.WorkspacePath, "proof")); err != nil {
		t.Fatal(err)
	}
	running, err := store.MarkTaskRunning(ctx, queued.ID, queued.UpdatedAt, 1)
	if err != nil {
		t.Fatal(err)
	}
	review := findReviewSubtask(t, store, ctx, task.ID)
	audit := &readyAudit{FakeKanbanStore: store, parentID: task.ID, reviewID: review.ID}
	w.store = audit
	w.dispatchProcess(ctx, *running, project, profile)
	if len(audit.consumedAtReady) == 0 || !audit.consumedAtReady[0] {
		t.Fatalf("review consumed when the parent went READY = %v, want true before the requeue", audit.consumedAtReady)
	}
}
