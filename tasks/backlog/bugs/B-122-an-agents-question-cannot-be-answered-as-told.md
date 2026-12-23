# B-122: An agent's question cannot be answered the way its ticket says

| Field | Value |
| --- | --- |
| Type | bug |
| Status | review |
| Priority | P1 |
| Sprint | backlog (found by SP-030, S23) |
| Severity | major |
| Links | `internal/kanban/intake_query.go` (`ListUnprocessedHumanComments`), `internal/kanban/events.go` (`AddComment`), `internal/queue/worker/hitl_tasks.go`, `docs/api-tasks.md` |

## Symptoms

A human answers an agent's question. agentd plans new tasks from the answer and gives the question itself to an agent as work.

## Repro

1. Run the task "Change the CLI output to the format the client asked for last week." on opencode. It asks, and a `Clarification required: ...` subtask appears for a human.
2. Do what the subtask says: "Add your response as a comment on this subtask and mark it COMPLETED."

## Expected

The subtask completes, and the first task runs again with the answer.

## Actual

- The comment moves the subtask to `IN_CONSIDERATION`. Marking it completed is then refused: `409 invalid task state transition: IN_CONSIDERATION -> COMPLETED`.
- Within 5 s the comment intake takes the answer as a change request. It creates new tasks under the question and hands the question to the system.
- An agent then runs the question. In one run it asked a human again. In another it reported completed after 40 s and 121,999 tokens, and three tasks then ran at once in the same workspace. One of them was the first task, which did get the answer.

## Notes

- `ListUnprocessedHumanComments` has no exception for the human subtasks (`models.HITLSubtaskTitlePrefixes`).
- The planner in these runs was the mock model, so the titles of the new tasks mean nothing. That intake planned at all is the bug.
- Completing the subtask first is refused too: it is `READY`, and `READY -> COMPLETED` is not allowed (`validTaskTransitions`). `RUNNING`, then `COMPLETED`, is allowed, but the first task can restart before the comment arrives, and intake still plans from the comment.
- No other path works. The web board and `agentd comment` use the same comment call, and `/human-resolution` takes only `Manual action required:` subtasks.
- Approving a tool call has the same problem: its subtask is also `READY` and says to mark it `COMPLETED`.
- Possible workaround: write the answer into the first task's description, then set the question to `FAILED` without a comment.
- The last four notes come from reading the code, not from a run, except the `/human-resolution` refusal.
- The unit tests miss this because the fake store accepts the transition.
- No e2e journey answers a clarification.

## Fix (2026-12-22)

- A human's comment on a question, a review or a tool approval is kept as the answer. The subtask does not move, and intake never plans from it (`Task.IsHumanDecision`).
- The human can complete such a subtask from `READY` (`Task.CanMoveTo`). Other tasks keep the usual transitions.
- Red first: `TestAHumanDecisionIsAnsweredAsItsSubtaskSays` found the subtask in `IN_CONSIDERATION`.
- On a real daemon with opencode, the answer was accepted and the first task ran again and completed. No other task was created.
- Not changed: a `Manual review required:` subtask still sends its comments to intake, and an answer after the 30-minute limit is kept but not used.
