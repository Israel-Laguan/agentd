# B-135: A running task cannot be stopped reliably

| Field | Value |
| --- | --- |
| Type | bug |
| Status | done |
| Priority | P1 |
| Sprint | backlog (found by the agenth end-to-end test, 2026-12-24) |
| Severity | major |
| Links | `internal/services/task_service.go` (`UpdateTaskState`, `PatchTask`), `internal/kanban/events.go` (`AddComment`), `internal/frontdesk/intake.go` (`releaseParent`), `internal/queue/worker/worker_support.go` (`heartbeatLoop`) |

## Symptoms

A person who marks a running task `FAILED` sees it stopped on the board, but the agent keeps running, edits files and spends tokens. A person who comments "stop" ends the run, but the task can start again.

## Repro

1. Start a task whose agent runs a long command.
2. `PATCH` the task to `FAILED`. Look for the agent's processes on the host.
3. Start another such task, and add the comment "Stop this task".

## Expected

- A task moved out of `RUNNING` has no process left soon after.
- A person can stop a task so that it stays stopped until they say otherwise.

## Actual

- **`PATCH` to `FAILED`:** the agent and its commands ran for over 3 minutes, until the daemon was stopped. The heartbeat logged a state conflict every 30 seconds and did nothing else.
- **Comment:** no process survived. Intake then set the task to `READY`, and it ran again 13 seconds later.

## Notes

- Only `AddComment` calls the canceller. `UpdateTaskState` and `PatchTask` never do.
- `releaseParent` sets every live task to `READY` once a plan exists. The planner in the test was a mock, so a real one may ask a question instead, which leaves the task waiting.
- Smallest fix: cancel the run when `PATCH` moves a task out of `RUNNING`. Then `FAILED` is the stop action, and a comment stays a change of plan.
- Test that the run's process group is gone, not only the task's state.

## Resolution

Done on `feat/s24-pr02`. `PATCH`, a split and the MCP tool `board.update_task_state` stop the run when they move a task out of `RUNNING`. A task stopped between its claim and its run never starts an agent. A comment stays a change of plan.

The Go test checks that the run ends and its jail is closed with the fake agent. A sandbox test checks that cancelling a jailed agent also ends the commands it started. No real agent was used.
