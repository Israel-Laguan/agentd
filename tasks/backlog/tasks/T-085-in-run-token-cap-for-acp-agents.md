# T-085: In-run token cap for ACP agents

| Field | Value |
| --- | --- |
| Type | task |
| Status | backlog |
| Priority | P3 |
| Sprint | none |
| Parent | none |
| Estimate | M (measure first) |
| Links | `docs/architecture.md` Danger A and Invariant 5, `internal/queue/worker/acp_routing.go`, `internal/queue/runaudit` `BudgetGuard`, `internal/gateway/budget.go` |

## Goal

Stop an ACP run that goes over `queue.token_budget` while it is still running. Today the budget is checked before each agent call and charged after it (`runaudit.NewBudgetGuard` in `acp_routing.go`). An external agent uses its own credentials outside the router and reports tokens only when the run ends, so one long run can spend far past the budget. The only in-run stops are `queue.task_deadline` and the agent's own limits. The owner decided on 2026-12-02 (S21 PR 04b) to track this.

## Done when

- [ ] Find out what token usage each supported agent (opencode, cline) reports over ACP during a run, if any, and record it with the protocol messages it comes in.
- [ ] If an agent reports usage during a run: charge it as it arrives and cancel the session when the budget runs out. The task then fails with a clear budget message, not a timeout.
- [ ] If no agent reports usage during a run: write that down in Danger A and close the ticket, or propose a proxy limit (turn count or wall time) for the owner to choose.
- [ ] A red-then-green Go test with the fake ACP agent: a scripted run that reports usage over budget is cancelled before it finishes.

## Notes

- A real-agent or live-provider run needs separate owner approval.
