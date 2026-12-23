# B-127: A rate limit from an agent stops the task instead of deferring it

| Field | Value |
| --- | --- |
| Type | bug |
| Status | backlog |
| Priority | P2 |
| Sprint | backlog (found running agenth, 2026-12-22) |
| Severity | major |
| Links | `docs/acp-adapters.md` (`quota_errors`), `internal/queue/worker/worker_handoffs.go` (`HandleGatewayError`, `handoffOrFail`) |

## Symptoms

One rate limit that outlasts the agent's own retries ends the task. Free models hit this often.

## Repro

1. Route `exec.turn` to an agent whose model server answers `429` with `Retry-After: 3600`.
2. Run a task with `healing.enabled: false`, and again with `true`.

## Expected

`docs/acp-adapters.md` says of quota errors: "The task is then deferred instead of failed". The task would run again after the limit resets.

## Actual

- Healing off: `FAILED` after one attempt, "will not be retried automatically".
- Healing on: `BLOCKED`, with a human task "Manual review required: AI providers unavailable".

Neither runs again by itself, although the error text held the wait: `(retry after 1h0m0s)`.

## Notes

- If stopping is intended, the document is what is wrong.
- agenth already waits out short limits, about a minute in all, or a `Retry-After` of up to 5 minutes.
