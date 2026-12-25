# B-117: A turn that ends for another reason is blamed on an old refused permission

| Field | Value |
| --- | --- |
| Type | bug |
| Status | done |
| Priority | P2 |
| Sprint | backlog (found by SP-030, S23) |
| Severity | minor |
| Links | `internal/agent/acp/process.go` (`turn`), `internal/agent/acp/client.go` (`refused`), B-116 |

## Symptoms

The failure reason on the task, in the retry event and in the note to the next attempt names the wrong cause.

## Repro

1. In one turn, the agent has a call refused, carries on, and makes more calls that succeed.
2. The agent then ends its turn as cancelled for another reason.

## Expected

The reason is the refusal only when the agent stopped because of it.

## Actual

`acp: turn ended on a refused permission: package installs are not allowed`. That refusal was at 22:52:58. The agent made more allowed calls after it and stopped at 22:53:20, during its 8th outcome report, after 7 were refused (B-116). The next attempt was told it had failed on a package install.

## Notes

- `session.refused` is cleared only when a turn starts. `turn` reads it whenever the stop reason is `cancelled`.
- opencode does end its turn on a refusal, so that case must keep its message (`TestTurnEndedAfterARefusalFails`).

## Resolution

Done on `feat/s24-pr03`. A refusal is forgotten when the agent starts another call.
