# B-121: The timeline does not say what opencode's tool calls did

| Field | Value |
| --- | --- |
| Type | bug |
| Status | ready |
| Priority | P2 |
| Sprint | backlog (found by SP-030, S23) |
| Severity | minor |
| Links | `internal/queue/worker/timeline.go` (`OnUpdate`), `docs/acp-agents.md`, T-061 |

## Symptoms

In a task run by opencode, the timeline shows that a file was read or a command ran, but not which one.

## Repro

1. Run any task on opencode 2.3.0.
2. Read its `TIMELINE` events.

## Expected

The file or command, as for cline.

## Actual

```text
tool_call    read [read] pending {}
tool_update  in_progress
tool_update  completed {"metadata":{"truncated":false}}
```

## Notes

- opencode starts a call with an empty input and sends the title and input in a later update. `OnUpdate` writes only the status and output of an update.
- `acpAttemptEvidence.record` and the driver's `noteToolCall` already merge these updates.
