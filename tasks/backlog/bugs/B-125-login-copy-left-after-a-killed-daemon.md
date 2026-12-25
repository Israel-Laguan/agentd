# B-125: A killed daemon leaves login copies in `$TMPDIR` for good

| Field | Value |
| --- | --- |
| Type | bug |
| Status | done |
| Priority | P2 |
| Sprint | backlog (found by SP-030, S23) |
| Severity | minor |
| Links | `internal/sandbox/egress_run.go` (`StartEgressRun`), `docs/acp-presets.md` (Limits), B-120 |

## Symptoms

`$TMPDIR` collects `agentd-acp-*` directories. Each holds a copy of the agent's login.

## Repro

1. Start a task on opencode.
2. Kill the daemon with SIGKILL while the task runs, and start it again.
3. Look in `${TMPDIR:-/tmp}/agentd-acp-*` after the task has completed.

## Expected

The next start removes what the killed one left.

## Actual

The directory stays: 73 MB, with `auth.json` (mode 0600). The agent process itself died with the daemon, and the task was picked up again and completed.

## Notes

- `docs/acp-presets.md` lists this as a limit. On a machine where `/tmp` is not cleared at boot, the copy outlives the login it was made from.
- A sweep at start must not touch the directories of another running agentd. They need an owner mark, such as a held lock or a pid.

## Resolution

Done on `feat/s24-pr03`. Each run holds a lock on a file in its directory, and the kernel frees the lock when the daemon dies. `agentd start` removes every `agentd-acp-*` directory whose lock is free.

- A directory without a lock file is kept, because an older agentd may still use it. Those left by earlier versions must be removed by hand, once.
- The login is removed before the lock file, so a removal that fails or is cut short is tried again at the next start.
- Where `$TMPDIR` does not support file locks, a run starts with a warning and its directory is not swept.
- Checked with two real daemons that shared a `$TMPDIR`, one killed by SIGKILL during a run and started again. Its `agentd-mcp-*` socket directory stays, but holds no login.
