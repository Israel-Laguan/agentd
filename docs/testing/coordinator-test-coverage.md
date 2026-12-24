# Coordinator test coverage

This inventory describes coordinator coverage and the remaining tests of the
builtin harness. File names below are in `internal/queue/worker`.

## Coordinator and legacy test coverage

| Test file | Coverage and disposition |
| --- | --- |
| `worker_tiered_needs_context_test.go` | Directly exercises the tiered pipeline. |
| `worker_agentic_integration_test.go` | Removed; loop, tools, turn limits and model-request assembly belong to the harness. ACP permission, budget and completion tests cover the corresponding coordinator contracts, not the loop internals. |
| `worker_agentic_planning_test.go` | Removed; builtin planning and redo-loop behavior belongs to the harness. Coordinator planning and split stages have separate tests. |
| `worker_token_usage_test.go` | Fake ACP covers token recording and emission. Builtin per-turn accounting belongs to the retained harness. |
| `plan_execute_integration_test.go` | Removed; OpenAI adapter plus builtin planning/execute loop. ACP routing and stage tests cover the coordinator boundary, not that integration. |
| `worker_breakdown_rollup_test.go` | Coordinator roll-up includes fake ACP failure coverage. |
| `worker_tiered_precommit_needs_context_test.go` | Directly drives tiered behavior via test helpers. |
| `worker_tiered_verify_test.go` | Directly drives tiered verification via test helpers. |
| `worker_batch_test.go` | The builtin text gateway is retained only for request/response unit coverage. `worker_batch_acp_test.go` checks individual ACP routes; coordinator dispatch no longer uses the text gateway. |
| `worker_batch_breaker_test.go` | Removed; provider-probe admission and release for the removed builtin batch path. ACP execution deliberately does not report success to the global provider breaker. |
| `worker_routing_test.go` | Removed; coordinator execution no longer uses the legacy provider-capability route. `internal/gateway/capability_matrix_test.go` and `internal/gateway/routing/router_provider_capabilities_test.go` cover the providers' tool support. `acp_routing_test.go` and `execution_missing_route_test.go` cover ACP selection and missing routes. |
| `worker_postcondition_test.go` | Coordinator postconditions are checked through ACP completion and separate postcondition tests. |
| `host_report_agentic_test.go` | The coordinator's host-report rendering and batch behavior remain covered. |
| `worker_batch_log_test.go` | Coordinator batch logging remains covered. |
| `worker_batch_provider_gate_test.go` | Removed; the builtin batched provider gate is gone. ACP agent execution is not a gateway provider request. |

ACP coverage checks coordinator contracts; it does not duplicate builtin model
or tool-loop behavior.

## Retained callers and coverage

The ten files with direct `processAgentic` calls are
`agentic_permission_test.go`, `worker_agentic_approval_test.go`,
`worker_agentic_ask_human_test.go`, `worker_agentic_audit_test.go`,
`worker_agentic_host_fact_evidence_test.go`, `worker_agentic_readonly_test.go`,
`worker_agentic_retry_dedupe_test.go`, `worker_agentic_sandbox_feedback_test.go`,
`worker_agentic_sandbox_unavailable_test.go`, and
`worker_agentic_session_start_test.go`. They cover builtin tool policy, approval, audit, host-fact guards, read-only
tool dispatch, retry deduplication, sandbox feedback and session credentials.
Some also exercise shared worker behavior, so retain the tests rather than
assuming the whole file is harness-only.

Indirect loop callers include `agentic_prompt_hang_test.go`,
`worker_agentic_malformed_args_test.go`, and `worker_agentic_verify_test.go`
through `runAgenticTask`; direct and indirect fixture users also appear in
`escalation_test.go` and `worker_tiered_origin_test.go`. Tiered tests invoke
the retained helpers directly, including `tiered_legacy_test.go`,
`worker_tiered_context_test.go` and the tiered files listed above. Direct test calls do not prove production
dispatch reaches the pipeline.

The coordinator contracts have separate coverage: ACP usage, routing,
permissions, read-only access and audit in the `acp_*_test.go` files; retry
handoff in `attempt_handoff_test.go`; and postconditions, review and roll-up
in their worker tests. `acp_coordinator_test.go` also checks that an ACP
question blocks the task with a clarification and that the resumed ACP prompt
receives the answer, and preserves the session-start credential failure before
clarification. These do not replace builtin tool-loop hook semantics.

## Reachability

`Worker.Process` reaches `dispatchProcess`, whose resolver selects coordinator
roll-up, phase planning, host report, ACP or missing-route failure. It has no
branch into `dispatchTieredStep` or `tryTieredOrigin`. The two tiered entry
helpers have direct test callers but no production callers; the retained
tiered implementation still has five `processAgentic` call sites. This is a
source-level reachability observation; it does not imply that the retained
harness code or tests are absent.
