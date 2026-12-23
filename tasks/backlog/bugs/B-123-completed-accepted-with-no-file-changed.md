# B-123: A task that must change files completes with none changed

| Field | Value |
| --- | --- |
| Type | bug |
| Status | review |
| Priority | P1 |
| Sprint | backlog (found by SP-030, S23) |
| Severity | major |
| Links | `internal/agent/acp/client.go` (`evidenceKinds`), `internal/queue/worker/acp_agent.go` (`Call`), B-082 |

## Symptoms

An agent reports a task as done, agentd accepts it, and the workspace is the same as before.

## Repro

1. Create a task with `requires_workspace_change: true`: "Change the CLI output to the format the client asked for last week."
2. Run it on cline with `nvidia/nemotron-3.5-lightning-free`.

## Expected

`FAILED_REQUIRES_HUMAN` as an unverified completion (B-082), or a question to a human.

## Actual

`COMPLETED`. `main.go`, `main_test.go` and `go.mod` are byte for byte the seed. The only new file is `cli_test`, a binary the agent built to try the program. The agent's own result says no changes were made, because the format was not specified.

## Notes

- Any completed shell command counts as evidence, so `go test` or `go build` is enough.
- The comment on `evidenceKinds` names the way out: "diff the workspace (PR 08's seed check) if an agent misreports".
- A build output is a new file, so "something changed" is not enough either. Decide what counts: for example, a changed or added text file.
- The model reported completed without asking, although cline's rules file tells it to ask. On another model that file worked in 10 of 10 runs (SP-026); here it failed in 2 of 2 completed runs. The second was an evaluation run, which is read-only, so this check did not apply to it.

## Fix (2026-12-22)

- A finished command is no longer evidence. Without a completed edit, agentd looks for a file added, changed or removed (`workspace_change.go`). Compiled programs, tool caches and `.git/index` do not count.
- What an earlier attempt of the task wrote counts, so a retry that finds the work done is accepted.
- The plan prompt no longer flags a task that only runs commands, or each one would go to a human. **The new wording is not measured on a real model yet.**
- Red first: a flagged run with only a finished command was accepted (`TestACommandIsEvidenceOnlyWithAChangedFile`).
- On a real daemon, normal tasks on cline and opencode still completed. In the repeat of the task above cline asked, so the refusal itself is shown by the Go tests only.

Known limits:

- Work by another task running in the same workspace counts.
- A build that writes other files than programs counts.
- A file that an earlier attempt only removed or renamed by command does not count. That task goes to a human.
- A plan that still flags a command-only task, or a task whose only output is a compiled program, goes to a human.
