# B-137: The human task after failed healing does not show the agent's error

| Field | Value |
| --- | --- |
| Type | bug |
| Status | done |
| Priority | P2 |
| Sprint | backlog (found by the agenth end-to-end test, 2026-12-24) |
| Severity | minor |
| Links | `internal/queue/worker/healing_split.go` (`handleHealingSplit`, `splitTask`), `internal/queue/worker/worker_healing_handoff.go` (`createHealingHandoff`), `internal/queue/planning/task_split.go` (`SplitMessages`), B-131 |

## Symptoms

A wrong API key or model name uses all attempts. The human task that follows does not mention either.

## Repro

1. Keep healing on, and point the agent at a model server that answers 401 (or 404 for an unknown model).
2. Run a task, and let the split stage return no subtasks.
3. Read the human task.

## Expected

The human task shows the agent's last error, and the split stage sees it too.

## Actual

After five attempts, "Last failure" says only `split stage returned no subtasks`. The task's events do show the 401 or 404.

## Notes

- `handleHealingSplit` passes its own error, or that fixed text, to `createHealingHandoff`. The agent's failure is not passed to it.
- `SplitMessages` sends only the title and description, so the split model cannot know that the key is wrong and splitting is useless.
- Fix: pass the last agent failure to both. Keep the split stage's own result next to it.
- That a 401 uses every attempt is a separate, known limit. B-131 covers the tune steps.

## Resolution

Done on `feat/s24-pr02`. The human task and the split prompt both hold the agent's last error. The split's own result is the handoff's reason.
