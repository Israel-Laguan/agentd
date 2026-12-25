# SP-031: What should assigning a non-ACP profile do to an execution task?

| Field | Value |
| --- | --- |
| Type | spike |
| Status | backlog |
| Priority | P3 |
| Sprint | none (raised by the review of PR 214, 2026-12-25) |
| Time box | half a day |
| Links | `internal/queue/worker/acp_routing.go` (`execRoute`), `internal/kanban/agent_profiles_repo.go` (`AssignTaskAgent`), `docs/acp-adapters.md`, `docs/architecture.md`, B-136 |

## Question

A person assigns a task to a profile that is not named after an ACP agent. Should agentd keep the stage's route, refuse the assignment, or tell the person that the agent does not change?

Today it keeps the stage's route and says nothing (B-136, the owner's choice on 2026-12-24). A reviewer read the assignment as a pin to that profile. A user may read it the same way.

## Output

- [ ] A list of what a non-ACP profile still changes for an ACP run, such as read-only access, required review and hooks.
- [ ] A decision: keep, refuse or warn, with the reason.
- [ ] If the behavior changes, a ticket for it. If not, a line in the UI or API docs that says what the assignment does.

## Out of scope

- A model agent that runs `exec.turn`. agentd only coordinates external agents.
- The healing ladder's `upgrade_model` step, which wins over any assignment.

## Notes

- `TestExecRoute` pins today's behavior.
- A refusal must not break a person who assigns a profile for its review or access settings.
