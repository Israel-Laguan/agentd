package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"agentd/internal/agent/acp"
	"agentd/internal/models"
	"agentd/internal/queue/safety"
)

// HITLMessage is the structured envelope for all human-in-the-loop
// messages. Humans who trust the agent can act on the header alone
// (Summary + Action + Urgency); the Detail section provides
// supporting context for those who need it.
type HITLMessage struct {
	Summary string
	Action  string
	Urgency string
	Detail  string
}

// FormatForHuman renders a HITLMessage into a scannable text block.
// The header (summary, required action, urgency) is separated from
// the detail section so humans can decide quickly.
func FormatForHuman(msg HITLMessage) string {
	var b strings.Builder
	b.WriteString("## Summary\n")
	b.WriteString(msg.Summary)
	b.WriteString("\n\n## Required Action\n")
	b.WriteString(msg.Action)
	b.WriteString("\n\n## Urgency\n")
	b.WriteString(msg.Urgency)
	if msg.Detail != "" {
		b.WriteString("\n\n---\n\n## Detail\n")
		b.WriteString(msg.Detail)
	}
	return b.String()
}

func (w *Worker) HandleGatewayError(ctx context.Context, task models.Task, err error) {
	ctx, cancel := pastDeadline(ctx)
	defer cancel()
	attemptOf(ctx).err = err.Error()
	if errors.Is(err, acp.ErrProvider) {
		w.waitForProvider(ctx, task, err)
		return
	}
	w.providerWaits.Delete(task.ID)                   // the waits in a row end with another error
	if errors.Is(err, models.ErrSandboxUnavailable) { // no retry can fix a missing jail (B-142)
		w.failTerminal(ctx, task, err, models.TaskStateFailed)
		return
	}
	if safety.ClassifiesAsBreakerFailure(err) {
		if errors.Is(err, models.ErrLLMQuotaExceeded) {
			if w.providerBreakers != nil {
				// Named after the task so a task that is not the probe updates the
				// failure count without settling the probe slot (B-014).
				w.providerBreakers.Get(w.lookupProvider(ctx, task)).RecordErrorFor(task.ID, err)
			}
			w.handoffOrFail(ctx, task, err)
			return
		}
		if w.breaker != nil {
			// The verdict that tripped the breaker is escalated and every failure
			// recorded before it is requeued. Asking IsOpen separately would make
			// all three in-flight verdicts escalate (B-017).
			if w.breaker.RecordErrorTrips(err) {
				w.handoffOrFail(ctx, task, err)
				return
			}
		}
		w.requeue(ctx, task, fmt.Sprintf("LLM outage: %v", err))
		return
	}
	w.handleAgentFailure(ctx, task, fmt.Sprintf("gateway error: %v", err))
}

func (w *Worker) handoffOrFail(ctx context.Context, task models.Task, err error) {
	if !w.healingEnabled {
		w.failTerminal(ctx, task, err, models.TaskStateFailed)
		w.Emit(ctx, task, "PROVIDER_EXHAUSTED_HANDOFF", "healing disabled; task failed: "+truncate(err.Error(), 500))
		return
	}
	w.createProviderExhaustedHandoff(ctx, task, err)
}

// lookupProvider returns the provider name configured for the task's agent.
// Returns an empty string on any error so callers can use it as a key prefix.
func (w *Worker) lookupProvider(ctx context.Context, task models.Task) string {
	profile, err := w.store.GetAgentProfile(ctx, task.AgentID)
	if err != nil || profile == nil {
		return ""
	}
	return profile.Provider
}

func (w *Worker) recordLegacyHandoffExpiry(ctx context.Context, task models.Task) bool {
	if err := recordHITLExpiry(ctx, w.store, task.ID, time.Now().Add(w.legacyHandoffTimeout)); err != nil {
		w.Emit(ctx, task, "ERROR", err.Error())
		return false
	}
	return true
}

func (w *Worker) createPromptHandoff(ctx context.Context, task models.Task, payload string) {
	_, _, err := w.store.BlockTaskWithSubtasks(ctx, task.ID, task.UpdatedAt, []models.DraftTask{{
		Title:       models.HITLSubtaskTitleManualAction + " command waiting for input",
		Description: "The worker detected an interactive prompt and could not safely recover automatically.\n\n" + truncate(payload, 1500),
		Assignee:    models.TaskAssigneeHuman,
	}})
	if err != nil {
		w.Emit(ctx, task, "ERROR", err.Error())
		return
	}
	attemptOf(ctx).result = attemptBlocked
	if !w.recordLegacyHandoffExpiry(ctx, task) {
		return
	}
	w.Emit(ctx, task, "PROMPT_HANDOFF", truncate(payload, 1000))
}

// createReviewHandoff blocks the task with a HUMAN subtask so a human
// can review the agent's draft output before the task is marked
// complete. Review feedback re-enters the loop as task-level context.
func (w *Worker) createReviewHandoff(ctx context.Context, task models.Task, draftOutput string) bool {
	if fresh, err := w.store.GetTask(ctx, task.ID); err != nil {
		slog.Warn("failed to refresh task version for review handoff", "task_id", task.ID, "error", err)
	} else if fresh != nil {
		if fresh.RunID != task.RunID {
			return false // the task's next run has it (B-138)
		}
		task = *fresh
	}
	var comments []models.Comment
	if strings.TrimSpace(draftOutput) != "" {
		comments = append(comments, workerComment(task.ID, hitlDraftReviewCommentPrefix+draftOutput))
		if rejected, ok := pendingReviewRejection(ctx, w.store, task.ID); ok {
			comments = append(comments, workerComment(task.ID, hitlReviewRejectionUsedPrefix+rejected))
		}
	}
	description := FormatForHuman(HITLMessage{
		Summary: "Review required before task completion",
		Action:  "Review the draft output below. Mark this subtask COMPLETED to approve, or add a comment with feedback and mark FAILED to request changes.",
		Urgency: "blocking",
		Detail:  truncate(draftOutput, 2000),
	})

	// One write: a stopped run fails it as a whole, so its draft cannot stay
	// behind for the next run's review to approve (B-138).
	_, _, err := blockWithComments(ctx, w.store, task.ID, task.UpdatedAt, []models.DraftTask{{
		Title:       models.HITLSubtaskTitleReview + " draft output pending approval",
		Description: description,
		Assignee:    models.TaskAssigneeHuman,
	}}, comments)
	if err != nil {
		w.Emit(ctx, task, "ERROR", err.Error())
		return false
	}
	if err := recordHITLExpiry(ctx, w.store, task.ID, time.Now().Add(DefaultApprovalTimeout)); err != nil {
		w.Emit(ctx, task, "ERROR", err.Error())
		return true // the handoff exists; only its expiry bookkeeping failed
	}
	w.Emit(ctx, task, "REVIEW_HANDOFF", truncate(draftOutput, 1000))
	return true
}
