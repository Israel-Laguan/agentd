# B-119: Nothing writes `tool_calls`, so `agentd report tools` is always empty

| Field | Value |
| --- | --- |
| Type | bug |
| Status | ready |
| Priority | P2 |
| Sprint | backlog (found by SP-030, S23) |
| Severity | major |
| Links | `internal/agent/hooks/hooks.go` (`RunPost`), `internal/queue/worker/worker_task_hooks.go` (`buildCoreHooks`), `docs/ai-usage-report.md` |

## Symptoms

`agentd report tools` and `GET /api/v1/reports/tool-use` have no data for tasks run by an external agent, which is every task now.

## Repro

1. Run any task on cline or opencode.
2. `select count(*) from tool_calls` in the daemon's database.

## Expected

One row per tool call, as `docs/ai-usage-report.md` says.

## Actual

0 rows after two cline attempts with 40 tool calls, and 0 in every other database of the spike, opencode included.

## Notes

- `HookChain.RunPost` has no caller outside tests: its caller was the builtin loop, which left in S21 and S22.
- So the other post hooks registered in `buildCoreHooks` do not run either: result scrubbing, injection resistance and the audit hook. An external agent reads its own tool results inside the jail, so the first two may have nothing to guard. Decide for each: wire it to the ACP updates, or delete it.
- The ACP updates give tool, path and status, so `tool_calls` can be filled from them.
