# B-126: A task that hits its deadline is retried forever

| Field | Value |
| --- | --- |
| Type | bug |
| Status | review |
| Priority | P1 |
| Sprint | backlog (found running agenth, 2026-12-22) |
| Severity | major |
| Links | `internal/queue/worker/worker_retry.go` (`handleAgentFailure`), `internal/queue/loop_dispatch.go` (`runDispatchedTask`), `internal/kanban/tasks_repo.go` (`ReconcileStaleTasks`) |

## Symptoms

When an agent is still running at `queue.task_deadline`, the task stays `RUNNING` with no agent. After `heartbeat.stale_after` it goes back to `READY` and runs again, without end. No human is asked, and each round can spend a full deadline of model calls.

## Repro

1. Route `exec.turn` to an ACP agent whose model server accepts the request and never answers.
2. Set `queue.task_deadline: 8s` and `heartbeat.stale_after: 10s`, so that a round is short.
3. Create a task and watch `retry_count`.

## Expected

The attempt counts as failed. The task is retried at once, and needs a human when the retry budget is spent.

## Actual

Four attempts in 90 s, and still going when the test stopped. `retry_count` stayed 0 and there was no `RETRY` event, only `HEARTBEAT_RECONCILE: daemon reset stale running task to READY`. The daemon logged:

```text
"level":"ERROR","msg":"failed to append event","type":"ERROR","err":"append event: context deadline exceeded"
```

With the default `stale_after` of 2m, the task was still `RUNNING` two minutes after its deadline.

## Notes

- `runDispatchedTask` puts the deadline on the context, and `handleAgentFailure` uses that same expired context for `IncrementRetryCount`. The write fails, and so does the event that would report it. Other cleanup in `loop_dispatch.go` uses `context.WithoutCancel` with a short timeout.
- A human comment cancels the context too, and logs the same error. There the task had already moved to `IN_CONSIDERATION`, so nothing was lost.
- Checked with healing off. The write comes before the healing steps, so healing on should do the same.

## Fix (2026-12-22)

A run that hit its deadline gets a live context, for at most 15 s in all, to record the failure (`pastDeadline`). The last 5 s are kept for the write after a slow step, such as the healing split's model call. A run cancelled by a daemon stop or a human comment is still not counted. Red first:

```text
--- FAIL: TestAnAttemptThatHitsTheDeadlineIsCounted/retries_left
    task = RUNNING with 0 retries, <nil>; want READY with 1
--- FAIL: TestAnAttemptThatHitsTheDeadlineIsCounted/budget_spent
    task = RUNNING with 0 retries, <nil>; want FAILED_REQUIRES_HUMAN with 1
```
