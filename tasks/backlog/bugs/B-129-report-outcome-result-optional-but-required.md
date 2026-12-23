# B-129: `report_outcome` marks `result` optional, then refuses a report without it

| Field | Value |
| --- | --- |
| Type | bug |
| Status | review |
| Priority | P2 |
| Sprint | backlog (found running agenth, 2026-12-22) |
| Severity | minor |
| Links | B-116, `internal/mcp/session.go` |

## Symptoms

An agent finishes, reports `completed` with a summary, and is refused. It has to send the summary again as `result`.

## Repro

1. Run a small task on agenth with `z-ai/glm-5.3:free`.
2. Look at the `report_outcome` calls.

## Expected

The tool's schema and its check agree: `result` is required, or the summary is enough.

## Actual

The first call was `{"outcome":"completed","summary":"Fixed the bug in calc.go: ..."}`. The answer was:

```text
error: result is required when completed. Call report_outcome again; a completed result must be: A JSON object whose summary is committed ...
```

The second call, 16 s later, repeated the summary inside `result` and was accepted.

## Notes

- Seen in several runs with this model. It usually recovers, but one correct evaluation run most likely failed on this.
- The B-116 fix accepts a plain-text `result`. It does not cover a missing one.

## Fix (2026-12-22)

A completed report without `result` is accepted when its summary satisfies the contract, as it does for a task's execution. Contracts that need more than text still refuse it. The test, `TestExecutionReportedWithOnlyASummaryCompletes`, failed before the fix.
