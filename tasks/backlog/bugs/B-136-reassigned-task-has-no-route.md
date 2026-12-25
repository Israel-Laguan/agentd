# B-136: A task assigned to any profile but `default` fails with no ACP route

| Field | Value |
| --- | --- |
| Type | bug |
| Status | done |
| Priority | P1 |
| Sprint | backlog (found by the agenth end-to-end test, 2026-12-24) |
| Severity | major |
| Links | `internal/gateway/route/table.go` (`IsPin`, `Resolve`), `internal/queue/worker/acp_routing.go`, `internal/queue/worker/execution_resolver.go`, `internal/services/task_service.go` (`AssignAgent`), `internal/queue/worker/worker_healing_handoff.go`, `docs/acp-adapters.md` |

## Symptoms

agentd tells people to "assign another agent" when a provider is out. Doing that fails the task.

## Repro

1. Route `exec.turn` to an ACP agent, and create a second agent profile named `second`.
2. Let a task wait for its provider (a 503 from the model server).
3. Assign the task to `second`.

## Expected

The other agent runs the task, or the assignment is refused with a message that says why.

## Actual

The assignment is accepted and the wait ends. The task then goes to `FAILED_REQUIRES_HUMAN` with `no ACP route for exec.turn (task agent "second")`. Assigning it back to `default` completed it.

## Notes

- Any `AgentID` other than `default` is a pin. A pin wins over every route, and the ACP routing refuses pins. So no other profile can run an `exec.turn` task.
- Two ways to fix it: let a profile name an ACP agent from `agents`, or refuse the assignment. The first makes the handoff's advice true. With the second, change the advice too.
- `docs/acp-adapters.md` says that assigning another agent ends the wait. It does not say that the task then fails.

## Resolution

Done on `feat/s24-pr02`. For `exec.turn`, a profile named after an ACP agent under `agents` runs on that agent. Any other profile takes the stage's route. On the healing ladder's `upgrade_model` step, the `healing.upgrade_model` agent runs the task instead. No database change.
