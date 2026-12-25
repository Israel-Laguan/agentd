# B-118: The note to the next attempt lists no files for cline

| Field | Value |
| --- | --- |
| Type | bug |
| Status | done |
| Priority | P2 |
| Sprint | backlog (found by SP-030, S23) |
| Severity | minor |
| Links | `internal/queue/worker/acp_attempt_evidence.go` (`appendTouchedFiles`), `internal/queue/worker/attempt_handoff.go`, `internal/agent/acp/permission.go` |

## Symptoms

After a failed cline attempt, the handoff note says no files were touched, although the attempt edited files.

## Repro

1. Run a task on cline that edits files and then fails (B-116 does it).
2. Read the attempt's `handoff` timeline row.

## Expected

The files the attempt edited.

## Actual

`note written: 2 failed calls, 0 files`, after two completed edits (`main.go`, `main_test.go`).

## Notes

- `appendTouchedFiles` reads paths only from a call's `locations` and diff content. cline puts the path in the call's input (`{"path": ..., "new_text": ...}`).
- The permission check already reads the path from the input, with the adapter's field names. Reuse that.

## Resolution

Done on `feat/s24-pr03`. With no `locations` or diff, the paths come from the call's input, read with the adapter's field names.

- cline reports an edit it could not make as `completed`, with `success: false` in the output. The driver now records it as failed, so the note lists it under the failed calls and not as a touched file.
- That closes a gap left by B-123: such an edit counted as evidence of work, so a task that requires a change could complete with nothing changed.
- Checked on the real cline 3.0.77 with a scripted model and no network.
