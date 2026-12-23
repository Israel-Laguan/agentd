# B-128: A short provider outage behind an agent uses up the retry budget

| Field | Value |
| --- | --- |
| Type | bug |
| Status | backlog |
| Priority | P2 |
| Sprint | backlog (found running agenth, 2026-12-22) |
| Severity | major |
| Links | `internal/agent/acp/errors.go`, `internal/queue/safety/breaker.go` (`ClassifiesAsBreakerFailure`), `internal/queue/worker/worker_handoffs.go` |

## Symptoms

If the model provider is down for half a minute, every task that an agent runs in that time ends up needing a human.

## Repro

1. Route `exec.turn` to an agent whose model server answers `500`, or is not running.
2. Run a task with `healing.enabled: false`.

## Expected

An outage opens the breaker and tasks wait, as when the gateway's own provider is unreachable.

## Actual

`FAILED_REQUIRES_HUMAN` 25 s after the first attempt began. That includes agenth's own 4 tries per attempt. Attempts are 2 s apart, and the breaker stayed `CLOSED` with 0 failures.

With healing on, the task used 5 attempts in 43 s. Between them agentd logged `TUNE` steps (lower temperature, more context), which cannot help with a 500. It then tried to split the task.

## Notes

- `errors.go` recognizes quota texts only. An agent's 5xx or refused connection never becomes `ErrLLMUnreachable`.
- Errors that no retry can fix (`401`, an unknown model, a missing profile, a missing executable) also use all 3 attempts. That is quick, about 6 s, and the last error is clear.
