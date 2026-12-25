# B-140: the note to the next attempt omits failed shell commands

| Field | Value |
| --- | --- |
| Type | bug |
| Status | done |
| Priority | P2 |
| Sprint | backlog (found by the review of S24 PR 03) |
| Severity | minor |
| Links | `internal/queue/worker/acp_attempt_evidence.go` |

## Symptoms

A shell command that exits nonzero is not listed among the failures handed to the next attempt.

## Actual

Both agents report such a call as `completed`, with the exit code where agentd did not look. cline sends a list with one result per command, each with `success`. opencode sends `{"metadata": {"exit": 3}}`. agentd read only a top-level `exitCode` or `exit_code`.

## Resolution

Done on `feat/s24-pr03`. `nonzeroExit` reads both forms. **Checked** on the real cline 3.0.77 and opencode 2.3.0 under agentd's driver, with a scripted model: `exit 3` is listed, and a command that succeeds is not.
