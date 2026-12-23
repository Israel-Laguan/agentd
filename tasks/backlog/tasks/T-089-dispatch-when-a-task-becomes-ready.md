# T-089: Start a task when it becomes ready, not at the next poll

| Field | Value |
| --- | --- |
| Type | task |
| Status | backlog |
| Priority | P2 |
| Sprint | none (found by SP-030, S23) |
| Parent | none |
| Estimate | S |
| Links | `internal/queue/loop.go` (`taskLoop`, `nextDispatchDelay`), `cmd/agentd/start_runtime.go` (`withLiveTaskNotifier`), `queue.poll_max_interval` |

## Goal

A task that becomes ready starts at once. Today it waits for the next dispatch tick. Ticks are 3 s apart at best, and the gap doubles on each tick that starts nothing, up to `queue.poll_max_interval` (10 s), also while other tasks are running. So the wait is anywhere from 0 to 10 s.

In SP-030 the second task of a chain was ready at 25.2 s and started at 32.2 s: 7 s idle after a 22 s task. Each task in a chain pays such a wait.

## Done when

- [ ] A task that becomes `READY` (new, unblocked by its parent, retried, or answered by a human) wakes the dispatch loop.
- [ ] Polling stays as the fallback, with its backoff.
- [ ] A test shows a dependent task starting well before the poll interval ends.

## Notes

- The store already tells the event bus about most task changes (`withLiveTaskNotifier`), but not about tasks inserted as `READY` (`InsertReadyTask`).
- Workaround until then: a lower `queue.poll_max_interval`.
