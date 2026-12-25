# B-121: The timeline does not say what opencode's tool calls did

| Field | Value |
| --- | --- |
| Type | bug |
| Status | done |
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

- opencode starts a call with no useful input (`{}`, or only `cwd` for a shell call) and sends the full input in a later update. The title stays the tool's name. `OnUpdate` writes only the status and output of an update.
- A completed edit does name its file, in the output.
- `acpAttemptEvidence.record` and the driver's `noteToolCall` already merge these updates.

## Resolution

Done on `feat/s24-pr03`. An update's row shows the call's input when it is new. Checked with a Go test, not on a real opencode run.
