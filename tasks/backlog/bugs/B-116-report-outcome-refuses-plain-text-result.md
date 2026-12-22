# B-116: `report_outcome` refuses a plain-text result until the agent gives up

| Field | Value |
| --- | --- |
| Type | bug |
| Status | review |
| Priority | P1 |
| Sprint | backlog (found by SP-030, S23) |
| Severity | major |
| Links | `internal/mcp/session.go` (`registerReportOutcome`), `internal/queue/worker/acp_execution.go` (`acpExecution`) |

## Symptoms

cline finishes a task correctly, reports it, and agentd refuses the report. cline sends the same report again until its turn ends, cancelled or with no outcome. The attempt fails and the whole task is retried.

## Repro

1. Route `exec.turn` to cline on `nvidia/nemotron-3.5-lightning-free`.
2. Run a small task (`make eval-agents AGENT=cline TASKS=small RUNS=1`).

## Expected

A completed report with a clear `summary` is accepted, or the refusal is one the agent can act on.

## Actual

Each call looked like `{"outcome":"completed","summary":"Added CountLines...","result":"Added CountLines function and tests"}`. Each answer was:

```text
error: json: cannot unmarshal string into Go value of type worker.acpExecution. Call report_outcome again; a completed result must be: A JSON object whose summary is committed ...
```

One attempt repeated this 8 times in 14 seconds, then ended; it had also been refused a package install, which is the failure agentd recorded (B-117). Three others failed on this alone, after 5 or 6 reports each. In another, the host's own checks passed (`go test` and the behavior check) and the task still went back to `READY`.

## Notes

- `result` is declared as `any`, so the tool's schema has no type for it. Only the tool's description and the error say it must be an object, and the error names a Go type.
- For `exec.turn` the result holds only a `summary`, which the tool already takes as its own argument.
- A string that holds JSON is already unwrapped (live smoke, 2026-11-05). Prose is not.
- A fix must keep refusing `result: {}` for contracts with required fields (`TestReportOutcomeWithAnInvalidResultIsASchemaErrorToTheAgent`).
- opencode makes the same mistake first. It works out the shape from the error and reports again, which costs a round.

## Fix (2026-12-22)

The execution result takes plain text as its summary. Other contracts are unchanged. Red first:

```text
--- FAIL: TestExecutionResultTakesPlainText (0.00s)
    acp_execution_result_test.go:20: Check("Added CountLines and tests") = , json: cannot unmarshal string into Go value of type worker.acpExecution; want "{\"summary\":\"Added CountLines and tests\"}"
```

On a real daemon, cline then completed the same task on its first attempt, in about 35 s.

A plain-text report of work that was not done is now accepted too. The missing check for changed files is B-123.
