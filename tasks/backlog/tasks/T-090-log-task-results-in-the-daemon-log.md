# T-090: Log how each task attempt ended

| Field | Value |
| --- | --- |
| Type | task |
| Status | backlog |
| Priority | P2 |
| Sprint | backlog (found running agenth, 2026-12-22) |
| Parent | none |
| Estimate | S |
| Links | `internal/queue/worker/worker_retry.go`, `internal/agent/acp/process.go` (`stderrTail`) |

## Goal

Someone who reads only the daemon's log can tell that a task failed, and why. Today the log has `routing decision` when an attempt starts and `connection closed` when it ends, the same for success and failure. In a task that failed three times on a 500, the word "500" is not in the log. The reason is only in the task's events and comment.

## Done when

- [ ] One line per attempt with the task, agent, attempt number, result (completed, retried, failed, blocked), duration, tokens and error.
- [ ] An agent's stderr can be seen while it runs, for example at debug level. Today it is kept only for the error of an agent that exits by itself.

## Notes

- agenth waits up to about a minute on rate limits. In that time neither the log nor the timeline shows anything. agenth plans a run log; stderr is the natural place for it, so it depends on the second point.
