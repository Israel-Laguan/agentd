# agentd Reference

See [`architecture.md`](architecture.md) for system node diagrams, data flows, and architectural invariants.

## API Migration Notes

- Breaking change (2026-05-27): task/project/comment payloads returned by API endpoints now serialize field names as `snake_case` (for example `id`, `project_id`, `state`, `created_at`) instead of legacy PascalCase keys (for example `ID`, `ProjectID`, `State`, `CreatedAt`).
- Affected clients should update JSON access patterns, `jq` selectors, and TypeScript/Python structs accordingly.
- The API path remains `/api/v1/`. There is no parallel PascalCase endpoint; all consumers must migrate.

### Deprecation timeline

| Phase | Date | Action |
| ------- | ------ | -------- |
| Breaking change | 2026-05-27 | snake_case keys are now the only format returned |
| Observation window | until 2026-06-27 | Monitor for integration failures; patch releases issued if critical regressions surface |
| Stabilisation | 2026-07-01 | snake_case contract considered stable; no further compatibility shims planned |

### Migration examples

**`jq` selectors**

```bash
# Before
curl .../api/v1/tasks | jq '.[].ID'
curl .../api/v1/tasks | jq '.[].ProjectID'

# After
curl .../api/v1/tasks | jq '.[].id'
curl .../api/v1/tasks | jq '.[].project_id'
```

**TypeScript**

```typescript
// Before
interface Task { ID: string; ProjectID: string; State: string; CreatedAt: string; }

// After
interface Task { id: string; project_id: string; state: string; created_at: string; }
```

**Python**

```python
# Before
task["ID"], task["ProjectID"], task["State"]

# After
task["id"], task["project_id"], task["state"]
```

> **Note for web-frontend consumers**: the mappers in `web/lib/mappers.ts` contain fallback chains that accept both the old PascalCase and new snake_case keys, so existing frontend code continues to work. External consumers (CLI tools, scripts, third-party integrations) do not have this fallback and must update their field access patterns.

## Feature Catalog

### Journey 1: Frontdesk Intake

| Feature | Description | Feature File |
| --- | --- | --- |
| Scope clarification | Multi-project requests are detected before planning and returned as a `scope_clarification` payload so the client can approve one scope at a time. | [`openai_intake.feature`](../internal/api/features/openai_intake.feature) |
| Intent classification | Chat is routed through a lightweight classifier. `status_check` requests return a database-backed summary, `plan_request` enters the planning flow, and `ambiguous` returns a clarification payload. | [`openai_intake.feature`](../internal/api/features/openai_intake.feature) |
| Big-file handling | Oversized user content is stashed to disk via `FileStash`. Chat intake sends path references through classification, then reads truncated contents only for planning. | [`chat_file_handling.feature`](../internal/api/features/chat_file_handling.feature) |
| Timeout reply | AI-core timeout failures are intercepted and returned as HTTP 200 with a deterministic `[SYSTEM]` assistant message instead of an error response. | [`chat_timeout.feature`](../internal/api/features/chat_timeout.feature) |

### Journey 2: Task Cycle, Cron, Permissions

| Feature | Description | Feature File |
| --- | --- | --- |
| User-editable cron | The daemon reads `<home>/agentd.crontab` for background job schedules. Recognized jobs include `task-dispatch`, `intake`, `heartbeat`, `disk-watchdog`, `hitl-reconcile` (default `@every 1m`), `memory-curator`, and `dream`. Standard 5-field entries and `@every <duration>` sub-minute entries are supported. | [`cron_schedule.feature`](../cmd/agentd/features/cron_schedule.feature) |
| Prompt recovery | Timed-out sandbox executions are scanned for interactive prompt patterns. On the agentic path, the first hang of a command returns corrective feedback so the model can rerun it non-interactively; if the same command hangs again, the task creates a HUMAN task. | [`agentic_prompt_hang_test.go`](../_harness/internal/queue/worker/agentic_prompt_hang_test.go) |
| Permission detection | `sudo` is blocked before execution. Agentic permission failures either receive one safe non-privileged alternative for a sandbox sudo refusal or create a HUMAN child task when recovery is unavailable. | [`agentic_permission_test.go`](../_harness/internal/queue/worker/agentic_permission_test.go) |
| Success-criteria check | A text-only finish is not COMPLETED while a success-criteria file it names is missing, empty, or no longer parses as Go. The task goes to a human. | [`worker_agentic_postcondition_test.go`](../_harness/internal/queue/worker/worker_agentic_postcondition_test.go) |
| Retry dedupe | A retry that re-sends the command which failed first in the previous attempt is refused, and that failure goes back to the model. The command is not run again. | [`worker_agentic_retry_dedupe_test.go`](../_harness/internal/queue/worker/worker_agentic_retry_dedupe_test.go) |
| Read-only workspace | A profile with `workspace_readonly` runs its bash with the workspace mounted read-only inside the jail, and its `write` tool is refused. The seeded `researcher` and the tiered `context` and `decision` steps use it. Without a jail the command is refused. | [`jail_readonly_test.go`](../internal/sandbox/jail_readonly_test.go) |
| Healing split breakdown | A task that keeps failing is split by the healing split stage (`create.split_task`). The parent moves to `BLOCKED`, child tasks are created, and the parent returns to `READY` after all children complete; the worker then rolls it up to `COMPLETED` without re-prompting the model (`TASK_BREAKDOWN_ROLLUP`). | [`self_healing.feature`](../internal/queue/features/self_healing.feature), [`worker_breakdown_rollup_test.go`](../internal/queue/worker/worker_breakdown_rollup_test.go) |

### Journey 3: System Resilience and Hardware

| Feature | Description | Feature File |
| --- | --- | --- |
| Network outage handoff | When the LLM circuit breaker stays `OPEN` beyond a threshold, a de-duplicated HUMAN diagnostic task is created under `_system`. | [`outage_handoff.feature`](../internal/queue/features/outage_handoff.feature) |
| Reboot recovery | Boot reconciliation records a global memory and creates a HUMAN review task explaining that interrupted tasks were caused by daemon restart, not task failure. | [`ghost_reconciliation.feature`](../internal/queue/features/ghost_reconciliation.feature) |
| Disk-space watchdog | A cron-driven loop creates a de-duplicated HUMAN task when free disk space falls below the configured threshold. | [`disk_watchdog.feature`](../internal/queue/features/disk_watchdog.feature) |
| Sandbox hardening | Sandbox output is capped and redacted, command paths are jailed, env vars are allow-listed, and Unix guardrails apply kill grace and resource limits. | [`sandbox_hardening.feature`](../internal/sandbox/features/sandbox_hardening.feature) |
| Task deadline reaper | Each dispatched worker goroutine runs under a `queue.task_deadline` wall-clock timeout. Stuck workers are cancelled and their semaphore slots released. | [`task_deadline.feature`](../internal/queue/features/task_deadline.feature) |
| Adaptive backoff polling | The dispatch loop doubles its polling interval when no tasks are found, capped at `queue.poll_max_interval`, and resets to the base interval on a successful claim. | [`adaptive_backoff.feature`](../internal/queue/features/adaptive_backoff.feature) |
| Dispatch panic safety | An outer `recover` in each dispatch goroutine prevents worker panics from crashing the daemon and guarantees the semaphore slot is released. | [`dispatch_panic_safety.feature`](../internal/queue/features/dispatch_panic_safety.feature) |

### Journey 4: Human Loop and Automation

| Feature | Description | Feature File |
| --- | --- | --- |
| Self-healing retry | Worker retries run through a deterministic healing ladder (lower temperature, increase context, compress, upgrade model, force split) before human handoff. | [`self_healing.feature`](../internal/queue/features/self_healing.feature) |
| AI Horde provider | Provider fallback can cascade through OpenAI, Ollama, and opt-in AI Horde before creating a HUMAN task on exhaustion. | [`ai_gateway_resilience_fallback.feature`](../internal/gateway/features/ai_gateway_resilience_fallback.feature) |
| Config flag | `agentd --config <file>` loads an explicit YAML config that overrides environment variables for keys present in the file. | [`config_flag.feature`](../cmd/agentd/features/config_flag.feature) |
| Phase planning cap | Plans are capped at `gateway.max_tasks_per_phase` tasks. Oversized plans are trimmed with a `Plan Phase N` continuation task. | [`phase_planning.feature`](../internal/queue/features/phase_planning.feature) |
| Phase cap enforcement (intake) | The intake stage deterministically trims oversized LLM plans to the configured cap and folds remaining tasks into a continuation task. | [`plan_phase_cap.feature`](../internal/stage/intake/features/plan_phase_cap.feature) |
| Truncation policies | Gateway truncation supports `middle_out`, `head_tail`, `summarize`, and `reject` policies with per-provider input budgets. | [`truncation_strategies.feature`](../internal/gateway/features/truncation_strategies.feature) |
| Heartbeat reconciliation | A periodic loop reconciles `RUNNING` tasks against OS PIDs and heartbeat timestamps, resetting stale tasks to `READY`. | [`heartbeat_reconciliation.feature`](../internal/queue/features/heartbeat_reconciliation.feature) |
| Librarian archival | Completed task logs are archived to tar.gz, summarized via map-reduce into durable memories, and cleaned after a grace period. | [`librarian_archival.feature`](../internal/memory/features/librarian_archival.feature) |
| Memory recall | FTS5-based recall pre-fetches relevant memories before LLM calls with namespace isolation and 500ms hard timeout. | [`recall_namespace.feature`](../internal/memory/features/recall_namespace.feature), [`recall_timeout.feature`](../internal/memory/features/recall_timeout.feature) |
| Memory dreaming | Nightly cron consolidates redundant memories via LLM merge and supersedes originals. | [`dream_consolidation.feature`](../internal/memory/features/dream_consolidation.feature) |
| User preferences | Human preferences are stored as `USER_PREFERENCE`-scoped memories and injected into chat prompts. | [`user_preferences.feature`](../internal/memory/features/user_preferences.feature) |
| Distillation discard | Empty or junk memory extractions are discarded rather than stored. | [`distillation_discard.feature`](../internal/memory/features/distillation_discard.feature) |

### Journey 5: Dynamic Workforce Manager

| Feature | Description |
| --- | --- |
| OpenAI tool calls | When a client lists `tools` on `POST /v1/chat/completions`, plan and status responses are returned as `create_plan` / `status_report` tool calls in addition to the JSON content. Wire compat is verified by round-tripping our response through the official `github.com/openai/openai-go/v3` types. |
| Streaming chat | `stream:true` switches the response to `text/event-stream` and emits `chat.completion.chunk` SSE frames terminated by `data: [DONE]`. |
| Agent registry | `GET/POST/PATCH/DELETE /api/v1/agents` manage `AgentProfile` rows. The `default` profile is protected from deletion, and any profile referenced by an existing task is refused on `DELETE` with 409 `STATE_CONFLICT`. |
| Manager loop | `POST /api/v1/tasks/{id}/assign` retargets to a different agent, `POST /api/v1/tasks/{id}/split` blocks the parent and creates ready subtasks, and `POST /api/v1/tasks/{id}/retry` returns a stuck task to `READY`. Reassignment of a `RUNNING` task is refused with 409. |
| Embedded agent snapshot | Task list/get/assign/retry responses inline the `AgentProfile` snapshot under `agent` so the cockpit avoids an extra round-trip per task. |
| Worker honours profile | Workers forward `profile.Provider`, `profile.Model`, `profile.MaxTokens`, and `profile.Temperature` into `gateway.AIRequest`. The router precedence is: explicit task `AgentID` pins or profile values > the `stages:` route for the call's purpose > the gateway cascade (`gateway.order`). |
| `ProviderUsed` identity | `ProviderUsed` in API responses and the `provider supports chat tools` startup log reflects the provider's `name` from the `gateway.providers` entry (e.g. `"groq"`, `"poolside"`). For the built-in `openai` slot, `ProviderUsed` is always `"openai"` regardless of `gateway.openai.base_url` — so an OpenAI adapter pointed at a third-party endpoint still reports `"openai"`. Custom named entries use their `name` field. See [`docs/openai-compatible-providers.md`](openai-compatible-providers.md). |
| Live cockpit | The SSE stream emits named `event:` lines (`task_failed`, `task_updated`, `log_chunk`, `agent_updated`, `agent_deleted`, `task_assigned`, `task_split`, `task_retried`, …) and accepts `?task_id=` or `?project_id=` to narrow the topic subscription. |

## Task States

| State | Meaning |
| --- | --- |
| `PENDING` | Waiting for prerequisite tasks to complete. |
| `READY` | All dependencies met; eligible for worker claim. |
| `QUEUED` | Claimed by the daemon semaphore; waiting for a worker slot. |
| `RUNNING` | A worker is actively executing the task. |
| `BLOCKED` | Parent task paused until child sub-tasks or human work complete. |
| `COMPLETED` | Task finished successfully. |
| `FAILED` | Task exhausted retries or was evicted. |
| `FAILED_REQUIRES_HUMAN` | Task evicted after max retries; human review required before retry. |
| `IN_CONSIDERATION` | Human comment interrupted the task; awaiting re-evaluation. |

## Event Types

| Event Type | Source | Meaning |
| --- | --- | --- |
| `PROMPT_DETECTED` | Worker | Interactive prompt detected in sandbox output after a timeout. On the agentic path, one per hang of a bash command. |
| `PROMPT_HANDOFF` | Worker | HUMAN task created for an interactive prompt that hung a second time. |
| `PERMISSION_HANDOFF` | Worker | Privileged work detected; HUMAN task created. |
| `PROFILE_UPGRADED` | System | A profile still in non-agentic mode was made agentic at startup. Written to the `_system` project. |
| `SANDBOX_VIOLATION` | Sandbox | Command blocked before execution due to sandbox policy (e.g., `sudo`, path escape). |
| `LOG_CHUNK` | Sandbox | Streaming stdout/stderr line emitted during command execution (after scrubber redaction). |
| `COMMAND` | Worker | Historical: only an old database holds it, since the legacy engine was removed (T-055b). Tool calls are recorded as `TOOL_CALL` and `TOOL_RESULT`. |
| `SANDBOX_BACKEND` | Worker | Historical: only an old database holds it, like `COMMAND`. |
| `TASK_BREAKDOWN` | Worker | Oversized task split into child tasks; parent blocked. |
| `TASK_BREAKDOWN_ROLLUP` | Worker | Resumed broken-down parent completed because all its breakdown subtasks completed; no LLM call. |
| `LLM_OUTAGE_HANDOFF` | Daemon | HUMAN task created for AI provider outage diagnostics. |
| `REBOOT_RECOVERY_HANDOFF` | Daemon | HUMAN review task created after resetting interrupted tasks on startup. |
| `RECOVERY_WORKSPACE_RESET` | Daemon | `recovery.clean_workspace_on_recover` emptied the project workspace of a task recovered at startup, before its re-run. |
| `RECOVERY_RESET_REFUSED` | Daemon | The reset was refused or failed (project not started empty, or another task that shares the workspace has begun or sits in a state outside PENDING/READY/QUEUED with no `started_at`); the recovered task is FAILED_REQUIRES_HUMAN. |
| `DISK_SPACE_CRITICAL` | Watchdog | Free disk space below configured threshold. |
| `TUNE` | Worker | Model parameters changed for a retry attempt. |
| `HEALING_SPLIT` | Worker | Repeated-failure task forced into the breakdown path. |
| `HEALING_HANDOFF` | Worker | Self-healing exhausted; HUMAN review task created. |
| `POISON_PILL_HANDOFF` | Worker | Task evicted after max retries; moved to FAILED_REQUIRES_HUMAN. The worker also comments on the task with the last error, the retry count and how to retry. |
| `PROVIDER_EXHAUSTED_HANDOFF` | Worker | All configured AI providers exhausted; HUMAN review task created. |
| `PHASE_PLANNING` | Worker | Phase-planning task completed; next batch of project tasks appended. |
| `HEARTBEAT_RECONCILE` | Daemon | Running tasks reconciled against heartbeat and OS PID state. |
| `LOG_ARCHIVED` | Librarian | Raw task logs archived before memory ingestion. |
| `MEMORY_INGESTED` | Librarian | Durable memory summary recorded for completed task logs. |
| `MEMORY_DISCARDED` | Librarian | Memory extraction was empty or junk; discarded without recording. |
| `EVENTS_PURGED` | Librarian | Curated events deleted after archive grace period expired. |

## Config Keys

| Key | Default | Meaning |
| --- | --- | --- |
| `gateway.truncation.strategy` | `head_tail` | Retained for the legacy builtin harness only (`head_tail` or `middle_out`); it cuts nothing for ACP agents. The `queue.agentic_context` budgets it used were removed. |
| `gateway.truncation.head_ratio` | `0.5` | Share kept from the head wherever `head_tail` applies (this strategy, or `gateway.truncator.policy`). |
| `gateway.truncation.max_input_chars` | `12000` | Not implemented: parsed and ignored. Use `gateway.truncator.max_input_chars`. |
| `gateway.truncation.stash_threshold` | _(configured)_ | Character threshold above which content is saved to the file stash. |
| `uploads_dir` | `<home>/uploads` | Directory for oversized uploaded or referenced file content. |
| `breaker.handoff_after` | `2m` | Duration the LLM breaker must stay open before creating a HUMAN outage task. |
| `breaker.open_timeout` | `5m` | How long an open LLM breaker pauses dispatch before admitting one probe task; a successful probe closes it, while a breaker-classified failure reopens it and restarts the timeout. A probe task that runs on an ACP agent makes no provider request, so its completion runs one small provider call (the startup warmup) and that call's result decides. Applies to the global breaker and each per-provider breaker; a task is handed to a human while its provider breaker is OPEN, but siblings wait (requeued) while that breaker's probe is still in flight. Non-positive values fall back to `5m`. |
| `recovery.clean_workspace_on_recover` | `false` | At boot, empty the workspace of a recovered task's project before the task re-runs. Applies only to projects created with `start_empty_workspace` and no `source_path` and not since hand-seeded (`POST /workspace/ready` clears the bit); refuses (and fails the task as FAILED_REQUIRES_HUMAN) otherwise, when any other task in the project is not untouched (PENDING/READY/QUEUED with no `started_at`, which also covers a QUEUED sibling that has not begun), or when a recovered task is no longer READY because it was claimed elsewhere. A refused task whose state cannot be persisted aborts boot rather than leaving it claimable. Stale-heartbeat recoveries are never reset. See [recovery-rerun.md](architecture/recovery-rerun.md). |
| `disk.free_threshold_percent` | `10.0` | Minimum acceptable free disk percentage. There is deliberately **no** `disk.check_interval`: the watchdog's cadence comes from the `disk-watchdog` line in `<AGENTD_HOME>/agentd.crontab` (see the cron row above), and the key is not read by any config struct. Set the interval there. |
| `healing.enabled` | `true` | Self-healing ladder and provider-exhaustion HUMAN handoffs. When `false`, failures terminate without healing subtasks (product HITL gates unchanged). |
| `healing.strategy` | `increase_effort` | Built-in healing ladder (`increase_effort` or `minimize_variables`). |
| `healing.steps` | _(empty)_ | Optional custom healing step list overriding the preset ladder. |
| `healing.max_adjustments` | `0` | Maximum healing steps before HUMAN handoff; `0` means full ladder. |
| `healing.max_healing_tasks` | `0` | Max HUMAN handoff subtasks per parent before failing; `0` means unlimited. |
| `healing.outage_handoff_enabled` | `true` | When `false`, skip `_system` "System Offline" tasks when the global breaker stays open. |
| `healing.upgrade_model` | _(empty)_ | Model override used by the upgrade healing step. |
| `healing.upgrade_provider` | _(empty)_ | Provider override used by the upgrade healing step. |
| `healing.context_multiplier` | `2.0` | Multiplier for increasing retry context budget. |
| `gateway.horde.base_url` | `https://aihorde.net/api` | AI Horde endpoint URL. |
| `gateway.horde.api_key` | `0000000000` | Optional AI Horde API key (anonymous default). |
| `gateway.horde.model` | _(empty)_ | AI Horde model selection. |
| `gateway.horde.timeout` | `5m` | Maximum wait time for an AI Horde queued generation. |
| `gateway.horde.poll_interval` | `4s` | Delay between AI Horde status checks (legacy key; populates `options.poll_interval` on the Horde provider entry). Prefer `options.poll_interval` under `gateway.providers` or the legacy horde block — see [`config-reference.md`](config-reference.md#custom-provider-registry). |
| `gateway.max_tasks_per_phase` | `7` | Maximum tasks Frontdesk may emit for a single planning phase. |
| `gateway.truncator.policy` | `head_tail` | Default truncation policy for outbound LLM requests. |
| `gateway.truncator.max_input_chars` | _(configured)_ | Default input character budget for the truncator. |
| `queue.task_deadline` | `10m` | Wall-clock timeout per dispatched worker task (the Reaper). |
| `queue.golden_cycle_cap` | `5` | Failed golden-check cycles before a task goes to `FAILED_REQUIRES_HUMAN`. |
| `queue.golden_stall_cap` | `2` | Consecutive failed cycles without more passing checks before `FAILED_REQUIRES_HUMAN`. |
| `queue.queued_reconcile_after` | `10m` | Minimum age of a QUEUED claim before orphan recovery resets it to READY. Independent of `task_deadline`. Set to `0` to disable. |
| `queue.poll_max_interval` | `10s` | Adaptive backoff ceiling when no tasks are available. |
| `agentic.approval_gates.enabled` | `false` | Gate the tools in `agentic.approval_gates.tools` on every profile. It switches only that global list: a profile's `gated_tools` (agents API) always gate, even when this is `false`. |
| `agentic.approval_gates.tools` | `[]` | Tool names whose calls wait for a HUMAN approval subtask before they run. Names match ignoring case. |
| `agentic.approval_gates.timeout` | `30m` | How long the human has to decide; then the task moves to `FAILED_REQUIRES_HUMAN`. |
| `agentic.audit.enabled` | `false` | Enable structured JSONL audit logging (separate from SSE events). Records: `tool_dispatch`, `turn_snapshot`, `history_edit`; tool args stored as SHA-256 hash only. |
| `agentic.audit.path` | `audit.jsonl` | Audit file path; relative paths resolve under agentd home (`ResolveAuditPath`). |
| `agentic.tool_manifest.enabled` | `false` | When true, filter gateway tool definitions by classified task type before the agentic turn loop. |
| `agentic.tool_manifest.min_confidence` | `0.35` | Minimum classifier confidence (0.0–1.0) to apply a manifest mapping; below threshold falls back to full agent tools. |
| `agentic.tool_manifest.mappings` | _(built-in defaults)_ | Map task type names (`summarize`, `code_gen`, `doc_qa`, `web_research`, `full_agent`) to tool names. Empty slice means no tools; `*` or omitted/nil mapping means all tools. In YAML, quote the wildcard: `code_gen: ["*"]` (unquoted `*` in `[*]` is alias syntax, not a literal string). |
| `sandbox.backend` | `auto` | Execution isolation: `auto` (bubblewrap where the binary and unprivileged user namespaces exist, filter-only elsewhere), `bubblewrap` (required: when the jail is unusable every command is refused and its task fails with the reason; the startup log is ERROR), or `filter-only` (lexical filter plus admission checks only). The bubblewrap jail has no network (B-086): a command reaches neither the host's loopback (the daemon's API) nor the internet, only a private loopback of its own. Dependency downloads (`go mod download`, `npm install`, `pip install`) fail inside it, so give the workspace vendored dependencies or a warm cache. |
| `sandbox.inactivity_timeout` | `60s` | Max silence on both stdout and stderr before sandbox timeout triggers; output on either stream resets it. |
| `sandbox.wall_timeout` | `10m` | Max wall-clock execution time for each sandbox command payload. |
| `sandbox.kill_grace` | `2s` | Grace window between SIGTERM and SIGKILL for timed-out process groups. |
| `sandbox.max_log_bytes` | `5242880` | Per-stream cap for final command output buffers with head/tail truncation marker. |
| `sandbox.env_allowlist` | `PATH,HOME,LANG,LC_ALL,USER` | Parent environment keys allowed into sandbox payload env vars. |
| `sandbox.extra_env` | `CI=true,DEBIAN_FRONTEND=noninteractive,NO_COLOR=1` | Forced non-interactive environment variables appended to payload env vars. |
| `sandbox.scrub_patterns` | `[]` | Extra regex patterns used by sandbox log scrubber before persistence. |
| `sandbox.toolchain_paths` | `[]` | Absolute host directories bound read-only into the bubblewrap jail at the same path, for toolchains installed outside `/usr` (e.g. `/home/me/.local/go`). Each one's `bin/` directory, or the directory itself when it has none, goes first on the jail's `PATH`. A path that is relative, `/`, missing or not a directory fails config load. |
| `sandbox.limits.address_space_bytes` | `2147483648` | Virtual-memory cap (`ulimit -Sv`, soft) set in the shell that runs each sandbox command. It bounds reserved address space, not resident memory. `go build`, `go test -race`, npm and a Node script holding 400 MiB fit under the default; raise it for a workload that reserves more. Before B-115 the `sandbox.limits` caps were set in a subshell and bound nothing. |
| `sandbox.limits.cpu_seconds` | `600` | CPU-time cap (`ulimit -t`) per process of a sandbox command. |
| `sandbox.limits.open_files` | `1024` | Open-file-descriptor cap (`ulimit -n`) per process of a sandbox command. |
| `sandbox.limits.processes` | `256` | Process and thread cap (`ulimit -u`), set only in the bubblewrap jail. There, the jail's user namespace makes it count the command's own processes. A filter-only command does not get it, because on the host it counts every thread the user runs, and a desktop's are already over 256. A limit the shell cannot set is skipped. The `sandbox.limits` caps apply to bash commands, not to an external ACP agent's process; see `sandbox.agent_limits`. |
| `sandbox.agent_limits.address_space_bytes` | `4294967296` | Virtual address-space cap (`ulimit -v`, soft and hard) for an external ACP agent's process and its children (T-081). It bounds reserved virtual memory, not resident memory: V8 reserves far more than it touches, and Node 24 does not start under 1 GiB. A synthetic Node 24 ACP agent peaked at 1.41 GiB virtual and 86 MiB resident over 500 prompts of 32 KiB; a real agent was not measured. An agent that needs more fails to start or dies on allocation, so raise this before disabling anything. |
| `sandbox.agent_limits.cpu_seconds` | `600` | CPU-time cap (`ulimit -t`, soft and hard) per agent process, counted cumulatively for each process over its whole life (one ACP call), not per prompt. Soft and hard are equal, so the kernel kills the process (SIGKILL) when it is spent, with no SIGXCPU grace. The synthetic agent used 0.12 s. The limits are set in the jail's shell before it starts the agent, and the agent is not started if they cannot be set. |
| `heartbeat.stale_after` | `2m` | Maximum age of a running task heartbeat before reset. |
| `librarian.retention_hours` | `24` | Age threshold before completed task logs are eligible for curation. |
| `librarian.archive_grace_days` | `30` | Days to retain archives after memory ingestion. |
| `librarian.chunk_chars` | _(configured)_ | Maximum character size of each map-phase summarization chunk. |
| `librarian.max_reduce_passes` | _(configured)_ | Maximum recursive reduce rounds before concatenating chunk summaries. |
| `librarian.fallback_head_tail_chars` | _(configured)_ | Characters to keep from head and tail in deterministic fallback extraction. |
| `librarian.recall_timeout` | `500ms` | Hard timeout for memory recall queries (Danger B). |
| `librarian.recall_top_k` | `5` | Maximum memories returned per recall query. |
| `librarian.preferences_top_k` | `3` | Not implemented: parsed and ignored; saved preferences are always recalled in full. |
| `librarian.dream_cluster_min_size` | `3` | Minimum cluster size for dream consolidation. |
| `librarian.dream_similarity_threshold` | `0.7` | Jaccard similarity threshold for memory clustering. |

## ACP Session Contract Tools

Each ACP session gets a scoped per-session MCP server (`internal/mcp/session.go`) with these contract and board-read tools:

| Tool | Purpose |
| --- | --- |
| `report_outcome` | Report task `completed` (with contract-validated `result`) or `failed` with `summary`. |
| `ask_human` | Suspend the stage with a question and optional choices (`needs_human`). |
| `get_context` | Return the context pack `agentd` built for the task (including curated project memory). |
| `remember` | Append 1–5 one-line project lessons (max 200 characters each) to `agentd`-owned project memory, capped at ~4,000 characters by dropping whole oldest entries. |
| `board.list_tasks`, `board.get_task`, `board.list_projects`, `board.get_project`, `board.list_comments` | Project-scoped read-only board queries. |
