# B-138: A stop that arrives late cancels the task's next run

| Field | Value |
| --- | --- |
| Type | bug |
| Status | backlog |
| Priority | P3 |
| Sprint | none (found by the review of PR 214, 2026-12-25) |
| Severity | minor |
| Links | `internal/services/task_service.go` (`stopRun`), `internal/mcp/server.go` (`registerUpdateTaskState`), `internal/queue/worker/worker_support.go` (`CancelRegistry`), `internal/queue/worker/acp_execution.go` (`executionAccess`), B-135 |

## Symptoms

A task that was just requeued loses its new run. It stays `RUNNING` with no agent until the stale-heartbeat sweep requeues it, 2 minutes by default. No retry is spent.

## Repro

Found by reading the code; not seen in practice. All of this must happen between the store write and the `Cancel` call after it:

1. A person moves a task from `RUNNING` to `READY`, or moves it to another state and someone retries it.
2. The dispatcher claims the task and its new run registers.
3. The stop from step 1 arrives. It names only the task, so it cancels the new run.

## Expected

A stop ends the run that the person saw, and no later one.

## Actual

`CancelRegistry` finds a run by its task ID, so a stop reaches the run that is registered at that moment. The old run does end, because a new run cancels the one it replaces.

## Notes

- A cancel handle taken before the write is not enough. A run can register between the handle and the write, and its agent then keeps running. That is worse than this bug.
- A full fix gives each claim its own ID, stored on the task row. The write returns the ID of the run it stopped, `Cancel` takes that ID, and `executionAccess` compares it before the agent starts.
- `AddComment` in `internal/kanban/events.go` stops a run the same way, so it needs the same fix.
