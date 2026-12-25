# B-120: Stopping the daemon never closes the worker

| Field | Value |
| --- | --- |
| Type | bug |
| Status | done |
| Priority | P3 |
| Sprint | backlog (found by SP-030, S23) |
| Severity | minor |
| Links | `internal/queue/daemon.go` (`Stop`), `cmd/agentd/start.go` (`runStartCommand`), `docs/acp-presets.md` (Limits) |

## Symptoms

Each normal stop leaves an `agentd-mcp-*` directory, holding only a dead `mcp.sock`, in `$TMPDIR`.

## Repro

1. Start a daemon whose routes name an `acp` agent.
2. Stop it with SIGTERM.
3. List `$TMPDIR/agentd-mcp-*`.

## Expected

The directory is gone. `docs/acp-presets.md` says the cleanup removes it when the daemon shuts the ACP runtime down.

## Actual

It stays, once per start. Seen on every clean stop in the spike, with no task running too.

## Notes

- `Daemon.Stop` calls `worker.Close`, which closes the MCP listener and removes the directory. Only `daemon_test.go` calls `Stop`.
- The run's own directory (`agentd-acp-*`, with the login copy) was removed on SIGTERM.

## Resolution

Done on `feat/s24-pr02`. `agentd start` closes the worker on every way out once it is built.
