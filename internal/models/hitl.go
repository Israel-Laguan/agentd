package models

import "strings"

// HITLExpiresAtCommentPrefix is stored in worker-agent comment bodies so the
// kanban HITL reconcile loop can read expiry from COMMENT events (payload is
// "author: body"; kanban strips the author via SplitCommentPayload).
const HITLExpiresAtCommentPrefix = "agentd:hitl:expires-at:"

// HITL subtask title prefixes for HUMAN subtasks created by worker handoffs
// and approval gates. Keep in sync with subtask titles in internal/queue/worker.
const (
	HITLSubtaskTitleApproveTool   = "Approve tool call: "
	HITLSubtaskTitleReview        = "Review required:"
	HITLSubtaskTitleClarification = "Clarification required: "
	HITLSubtaskTitleManualReview  = "Manual review required:"
	HITLSubtaskTitleManualAction  = "Manual action required:"
)

// HITLSubtaskTitlePrefixes lists all known HITL subtask title prefixes.
var HITLSubtaskTitlePrefixes = []string{
	HITLSubtaskTitleApproveTool,
	HITLSubtaskTitleReview,
	HITLSubtaskTitleClarification,
	HITLSubtaskTitleManualReview,
	HITLSubtaskTitleManualAction,
}

// IsSelfHealingHandoffTask reports tasks created by the self-healing ladder or
// provider-exhaustion handoffs (manual-review HUMAN subtasks). Used to filter
// observability APIs; product HITL gates use other title prefixes.
func IsSelfHealingHandoffTask(t Task) bool {
	return t.Assignee == TaskAssigneeHuman &&
		strings.HasPrefix(t.Title, HITLSubtaskTitleManualReview)
}

// IsHumanDecision reports a HUMAN subtask whose answer resumes the blocked
// parent: a question, a review or a tool approval. A human comment on it is the
// answer, never a change request for intake (B-122).
func (t Task) IsHumanDecision() bool {
	return t.Assignee == TaskAssigneeHuman &&
		(strings.HasPrefix(t.Title, HITLSubtaskTitleClarification) ||
			strings.HasPrefix(t.Title, HITLSubtaskTitleReview) ||
			strings.HasPrefix(t.Title, HITLSubtaskTitleApproveTool))
}

// CanMoveTo is State.CanTransitionTo, plus what a human decision allows: nobody
// runs it, so the human completes it without it ever being RUNNING.
func (t Task) CanMoveTo(next TaskState) bool {
	if next == TaskStateCompleted && t.IsHumanDecision() &&
		(t.State == TaskStateReady || t.State == TaskStateInConsideration) {
		return true
	}
	return t.State.CanTransitionTo(next)
}

// IsHITLSubtaskTitle reports whether title was created by a HITL handoff or gate.
func IsHITLSubtaskTitle(title string) bool {
	for _, prefix := range HITLSubtaskTitlePrefixes {
		if strings.HasPrefix(title, prefix) {
			return true
		}
	}
	return false
}

// ChildResolvedForParentUnblock mirrors kanban childResolvedConditionSQL: a child
// is resolved for parent-unblock when COMPLETED, or FAILED on a HITL subtask title.
func ChildResolvedForParentUnblock(state TaskState, title string) bool {
	if state == TaskStateCompleted {
		return true
	}
	if state == TaskStateFailed {
		return IsHITLSubtaskTitle(title)
	}
	return false
}
