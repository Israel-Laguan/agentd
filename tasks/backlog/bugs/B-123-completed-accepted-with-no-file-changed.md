# B-123: A task that must change files completes with none changed

| Field | Value |
| --- | --- |
| Type | bug |
| Status | ready |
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
