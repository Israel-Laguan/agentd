# Configuration Reference (Extended)

Copy-paste YAML template: [`config.reference.yaml`](../config.reference.yaml).

Key defaults and semantics: [`reference.md`](reference.md#config-keys).

Precedence (highest wins): CLI flags → explicit `--config` file → `AGENTD_*` env → `<home>/config.yaml` → compiled defaults.

Repo or home `.env` files are loaded into `AGENTD_*` at startup (they do not export variables to your shell). When a merged env value overrides the same key in `config.yaml`, agentd emits `config: key overridden by env` at INFO during `Load` (for example when `AGENTD_GATEWAY_ORDER` in `.env` replaces `gateway.order` in `~/.agentd/config.yaml`). Run `agentd config show` to print resolved gateway-related keys with source annotations.

## Filesystem layout

Effective home is resolved from `--home`, `AGENTD_HOME`, or `.env` (CWD then `~/.agentd/.env`) before `config.yaml` is read. The `home:` key in the template is informational only and cannot override that resolved path.

## API

When `api.materialize_token` is non-empty, `POST /api/v1/projects/materialize` (and `workspace/ready`, `human-resolution`) requires header `X-Agentd-Materialize-Token` with that exact value. The CLI `agentd ask` sends it automatically. Requests whose `Origin` is `api.ui_origin` skip the token.

`api.ui_origin` (default `http://localhost:3000`) is the web UI's origin. The daemon sends CORS headers only to it, accepts browser writes only from it, and lets those writes skip the materialize token. Set it to the exact `scheme://host:port` the UI is served from; `""` trusts no browser origin.

`api.source_root` (default: your home directory, `~` is expanded) limits `source_path` on materialize. The path, after following symlinks, must be under this root, and must not be the agentd home, inside it, or a parent of it. Otherwise materialize returns `400`. `""` refuses every `source_path`.

`api.allowed_hosts` (list, default empty) names extra `Host` header values the API accepts. Loopback names (`localhost`, `127.0.0.1`, `::1`) always pass; any other `Host` gets `403`. Add an entry when clients reach the daemon under another name, for example `agentd` for a compose service name. An entry without a port matches any port; `agentd:8765` matches only that port. Env: `AGENTD_API_ALLOWED_HOSTS` (space-separated). See the write guard in [`api-testing.md`](api-testing.md#write-guard).

## Gateway

Tool/JSON fallback behavior is documented in [`provider-tool-calling.md`](provider-tool-calling.md).

### Custom provider registry

The `gateway.providers` list registers one or more provider entries. Each entry must set at least
one of `name` or `adapter` (non-empty after trimming whitespace); otherwise config load fails.
`name` is the operator-facing identifier referenced by `gateway.order` (defaults to the entry's
`adapter` value when omitted); `adapter` selects the Go backend implementation.

Multiple entries may share the same `adapter` at different `base_url` values — each becomes an
independent backend. This enables cascading two OpenAI-compatible endpoints, which is impossible
with the legacy per-vendor slot schema:

```yaml
gateway:
  providers:
    - name: openai
      adapter: openai
      base_url: "https://api.openai.com/v1"
      api_key_env: OPENAI_API_KEY
      model: "gpt-4o-mini"
    - name: poolside
      adapter: openai
      base_url: "https://inference.poolside.ai/v1"
      api_key_env: POOLSIDE_API_KEY
      model: "poolside/laguna-m.1"
      capabilities:
        chat_tools: true
  order: [openai, poolside, anthropic]
```

Adapter-specific settings belong in `options` (each adapter reads its own keys; unknown keys
log a warning and are ignored):

```yaml
gateway:
  providers:
  - name: horde
    adapter: horde
    base_url: "https://aihorde.net/api"
    options:
      poll_interval: "5s"
  order: [openai, horde]
```

Single custom entry (e.g. vLLM or LM Studio alongside the named OpenAI slot):

```yaml
gateway:
  providers:
    - name: vllm
      adapter: openai
      base_url: "http://127.0.0.1:8000/v1"
      model: "your-model-name"
  order: [openai, vllm]
  openai:
    base_url: "https://api.openai.com/v1"   # key from OPENAI_API_KEY
```

Legacy flat keys (`gateway.openai.*`, `gateway.anthropic.*`, etc.) are still supported and produce
an implicit entry with `name` matching the vendor (e.g. `name: openai, adapter: openai`). Existing
deployments require no config changes. A flat slot reads `api_key` or the vendor's environment
variable (`OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `GEMINI_API_KEY`); `api_key_env` works only on
`providers` entries.

All fields per entry:

| Field | Notes |
| --- | --- |
| `name` | Optional; defaults to the entry's `adapter` value when omitted. Must be unique after defaulting — duplicate names (explicit or implicit) are rejected at config load. Referenced by `gateway.order` and `req.Provider`; use distinct names when running multiple entries with the same adapter (e.g. `openai` + `poolside`, both `adapter: openai`). |
| `adapter` | Optional; defaults to the entry's `name` when omitted. Backend implementation: `openai`, `anthropic`, `ollama`, `llamacpp`, `horde`. Legacy configs may use `adapter: gemini`; canonicalization remaps `adapter: gemini` to `openai` regardless of `name`. Prefer explicit `name: gemini` with `adapter: openai`. |
| `base_url` | Provider endpoint URL. |
| `model` | Default model for this entry. |
| `api_key_env` | Env var name to read the API key from at startup. |
| `api_key` | Inline API key (prefer `api_key_env`). |
| `health` | Health-check variant: `api_key`, `ollama`, `llamacpp`, `horde`, or empty (adapter default). |
| `capabilities.chat_tools` | Override adapter default for chat tool support (`true`/`false`). |
| `options` | Adapter-specific key/value map. Each adapter reads only its known keys; unrecognized keys log a warning at startup and are ignored. Example: Horde `poll_interval` (duration string). Invalid typed values for known keys fall back to adapter defaults with an error log. |

### Provider blocks

- **openai / anthropic / gemini**: set `api_key` in YAML or via `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, or `GEMINI_API_KEY`.

#### `gateway.gemini`

Built-in slot for Google's OpenAI-compatible Gemini endpoint (uses the `openai` adapter internally):

| Key | Default | Notes |
| --- | --- | --- |
| `gateway.gemini.base_url` | `https://generativelanguage.googleapis.com/v1beta/openai` | OpenAI-compatible base URL |
| `gateway.gemini.api_key` | `""` | Inline key; prefer `GEMINI_API_KEY` in `.env` |
| `gateway.gemini.model` | `""` | No built-in default (past ids have gone stale/404); set explicitly |
| `gateway.gemini.max_input_chars` | `0` | `0` inherits `gateway.truncator.max_input_chars` |
| `gateway.gemini.timeout` | `5m` | Per-request HTTP timeout |

Gemini-only quick start (warmup skip, profile PATCH, healing): [README § First Run](../README.md#first-run).

- **ollama / llamacpp**: local inference endpoints; set `model` to match your deployed model.
- **horde**: AI Horde fallback; anonymous key `0000000000` is valid.
- **max_input_chars**: `0` inherits `gateway.truncator.max_input_chars`.
- **warmup_enabled**: set `false` or use `agentd start --skip-llm-warmup` to skip billable startup probe.

### Routing: agents and stages

`agents:` names the targets a route can send a call to: model agents and, from T-042, `acp` agents. `stages:` keys a route by purpose (the names in `internal/gateway/spec/purpose.go`, such as `create.elicit` or `exec.work_plan`) and gives it a `default` agent and an ordered list of `rules`. The first rule whose `when` holds picks its `use` agent. With no matching rule, the `default` applies. With neither, the call takes the gateway cascade (`gateway.order`), exactly as it did before routing existed, so a config with neither section changes nothing.

```yaml
agents:
  quick: { provider: gemini, model: gemini-2.5-flash }   # kind: model (the default), L1
  local: { provider: ollama, model: llama3:8b }
  # coder: { kind: acp, preset: opencode, model: "opencode/deepseek-v4.1-flash-free" }  # L3
stages:
  create.elicit:
    default: quick
  exec.work_plan:
    default: local
    rules:
      - when: { requires_workspace_change: true }
        use: quick
  # exec.turn:
  #   default: coder
  create.split_task:
    default: quick
    # rules:
    #   - when: { requires_workspace_change: true }   # touches code: needs L3
    #     min_level: L3
    #     use: coder
```

- An agent's `kind` sets its level; `level` was removed and fails at load, so a config cannot make a model claim L3.
  - `model` (the default) is a single gateway call, level `L1`. It has a `provider` (required) and an optional `model`.
  - `acp` is an external agent driven over ACP (T-042), level `L3`. It has a `preset` (`opencode`, `cline`, or the name of an [adapter file](acp-adapters.md) in `<home>/adapters/`) and a `model` (both required: a preset's default model may be paid, so name a free one). An unknown preset fails at load. `executable` (optional) is the agent binary; the default is the preset's command on `PATH` (`opencode`; for `cline`, the compiled `.cline` next to the Node wrapper). `credentials` (optional, `~/` expanded) is your own login file, which each run reads and copies only its own provider entries from; it must not be a symlink; the default is `~/.local/share/opencode/auth.json` or `~/.cline/data/settings/providers.json`. See [acp-presets.md](acp-presets.md).
- A purpose declares the minimum level it needs; a route to an agent below that level fails at load. `exec.turn` needs L3, so only an `acp` agent can take it. `overhead.subagent_turn` needs L3 too, but no `acp` agent can run it yet, so it cannot be routed.
- An `acp` agent replaces the whole stage agent, so it can take only the purposes whose agent the worker picks: `create.elicit`, `create.split_task`, `create.next_phase`, `exec.work_plan` and `exec.turn`. Any other purpose is a gateway call, and routing it to an `acp` agent fails at load. A task routed to an `acp` agent on `exec.turn` runs on it whole (no tiered split). Each call starts the agent for the task's workspace, and its permission requests pass the task's hooks and the worker's denylist. The call is recorded in `ai_calls` with provider `acp` and the preset as the model; cline reports no usage, so its rows have zero tokens and the model `cline (no usage reported)`.
- `when` keys: `requires_workspace_change` (`true` or `false`), which matches tasks that must change the workspace. A task whose plan omitted the field is unclassified and matches neither value, so it takes the default. A rule needs a condition and a `use`.
- `min_level` (`L1` or `L3`) on a rule raises the level a matching call needs, so its `use` agent must provide it. It can only raise the purpose's minimum: a rule that would lower it fails at load. The raised level is the one logged and recorded in `ai_calls.required_level`.
- An explicit `AgentID` on a task or a tier step is a pin. It wins over every rule and injects no provider or model. The seeded `default` profile is not a pin, so tasks on it follow their stage's route.
- Every decision logs one `routing decision` line with the purpose, the required level, the rule that matched and the agent chosen: at Info, or at Debug when the call takes the cascade.
- Every task attempt ends with one `task attempt ended` line: `task_id`, `agent`, `attempt` (0 for the first, as in the timeline), `result` (`completed`, `retried`, `failed`, `blocked`, or `stopped` when it ended without settling the task: it was cancelled, the task could not be read, or its result could not be stored), `duration`, `tokens` (left out when the agent reports none) and `error` (scrubbed). It is at Warn when there is an error, else at Info. With `log_level: debug`, each line an ACP agent writes to stderr is logged as `agent stderr` while it runs.
- Unknown agents, unknown keys, bad rules and routes below a purpose's level all fail at config load.

`gateway.role_models` was removed. Setting it fails at load and names `stages` and `agents` as its replacement. `agentic.capability_routing` and `agentic.model_routing` were removed too, and also fail at load. The seeded `default` profile uses empty `provider`/`model` and follows stage routes. The other built-in profiles from `agentd init` (such as the `tier-*` step profiles) are `AgentID` pins: with empty `provider`/`model` they take the gateway cascade, and a manual PATCH can give them explicit values, but no stage route applies to them. See [init-startup.md](init-startup.md). A routed non-tool provider is skipped when another candidate supports tools; it gets JSON fallback only when no candidate supports tools.

### Truncation

`truncator.policy` (`head_tail`, `middle_out`, `summarize`, or `reject`) controls gateway request truncation. `truncation.strategy` (`head_tail` or `middle_out`) is still parsed but only the retained legacy harness reads it. `truncation.head_ratio` selects the retained head share, and `truncation.stash_threshold` sets the file-stash offload. `truncation.max_input_chars` is not implemented: use `truncator.max_input_chars`.

### MCP servers

External tool servers via Model Context Protocol (config key `gateway.mcp_servers`; formerly `gateway.capabilities`):

```yaml
gateway:
  mcp_servers:
    - type: mcp
      name: "github"
      server_url: "https://api.example.com/mcp"
      auth:
        type: bearer
        token: "${MCP_TOKEN}"
```

## Agentic

The remaining settings configure shared coordinator controls. External agents own their execution loops.

| Key | Notes |
| --- | --- |
| `approval_gates` | Gates configured tools on a human approval. A profile's `gated_tools` always gate; `enabled` adds the global list. `timeout` defaults to `30m`. |
| `audit` | Controls the structured JSONL audit log. |
| `external_tools` | Configures which external tool results receive injection-resistance wrapping; an empty list wraps all non-builtin tools. |
| `disable_credential_detection` | Disables the credential detection hook when true. |
| `scheduler` | Cron/deferred dispatch, checked every `tick_interval` (default `1m`); task fields: `id`, `cron_expr`, `run_after`, `task_type`, `context_fn`, `context_args`, `output_target`, `title`, `description_template`, `project_id`. A task runs in its `project_id`, else `scheduler.project_id`; with neither, config load fails when the scheduler is enabled (B-076). A `run_after` task without `cron_expr` runs once, and a restart does not run it again (B-088). |
| `batching` | Configures grouping of eligible claimed tasks; ACP execution tasks run separately. |
| `tool_manifest` | Filters tool definitions by task type and affects batch eligibility. |

### Removed execution settings

Config loading rejects these former builtin-harness settings in config files, environment variables and `.env` files. Delete them; external ACP agents configure their own execution behavior.

- `agentic.context_warning_threshold`, `agentic.tool_failure_streak`, `agentic.topic_guard`, `agentic.tool_rate_limits`, `agentic.review`, `agentic.skills`, `agentic.file_context`, `agentic.planning` and `agentic.tool_credentials`.
- `queue.max_tool_iterations` and all `queue.agentic_*` settings, including `queue.agentic_truncator_max`, `queue.agentic_character_budget` and `queue.agentic_context`.
- `tiered` and `plugins`, including their nested settings.
- `healing.strategy`, `healing.upgrade_provider` and `healing.context_multiplier`.

## Healing

| Key | Notes |
| --- | --- |
| `healing.enabled` | Self-healing ladder and provider-exhaustion HUMAN handoffs. When `false`, failures terminate without healing subtasks. |
| `healing.steps` | Steps after each failed attempt, in order: `retry`, `upgrade_model`, `split_task`, `human_handoff`. Empty means `retry`, `retry`, `upgrade_model` (only when `healing.upgrade_model` is set), `split_task`, `human_handoff`. |
| `healing.max_adjustments` | Max healing steps before HUMAN handoff; `0` = full ladder. |
| `healing.max_healing_tasks` | Max HUMAN handoff subtasks per parent before failing; `0` = unlimited. |
| `healing.outage_handoff_enabled` | When `false`, skip `_system` "System Offline" tasks when the global breaker stays open. |
| `healing.upgrade_model` | Name of an ACP agent under `agents`. The attempt after the `upgrade_model` step runs on it, whatever agent the task is assigned to. |

## Channel

Dispatch validation defaults apply when absent. Set both `max_message_size` and `rate_limit` to `0` to disable the channel gate entirely.

- **max_message_size**: bytes; `0` = unlimited. Reject payloads above threshold when `> 0`.
- **rate_limit**: max task admissions per task within `rate_window` (queue path keys `session_id` to task ID); `0` = unlimited.
- **rate_window**: sliding window in seconds for per-session rate limiting.

## Librarian

`librarian.*` tunes memory retention, chunking, recall and dream clustering; `config.reference.yaml` lists the keys and defaults. `librarian.preferences_top_k` is not implemented: it is parsed and ignored, because saved preferences are always recalled in full.

## Queue

Cron schedules live in `<home>/agentd.crontab`.

| Key | Notes |
| --- | --- |
| `task_deadline` | Wall-clock timeout per worker task (the Reaper). |
| `queued_reconcile_after` | Min age before resetting stale `QUEUED` claims; independent of `task_deadline`. |
| `golden_cycle_cap` | Failed golden-check cycles before a task goes to `FAILED_REQUIRES_HUMAN` (default `5`). |
| `golden_stall_cap` | Consecutive failed cycles without more passing checks before `FAILED_REQUIRES_HUMAN` (default `2`). |
| `token_budget` | Worker-level per-task token cap; `0` = unlimited. An agent that reports no usage (the cline preset) is not counted against it. `gateway.budget` (`tokens_per_task`) is not implemented (parsed and ignored); use this key. |
| `hitl.legacy_handoff_timeout` | Prompt/permission/healing/provider handoffs. Tool approval uses `agentic.approval_gates.timeout`; review and clarification use a fixed 30m. |
| `split.max_depth` | Max parent→child split generations before a HUMAN handoff, for the healing split (`0` = no cap; default `2`). Replaces the removed legacy `max_breakdown_depth` key. |
| `split.max_subtasks` | Max subtasks from one split (`0` = no cap; default `5`). Replaces the removed legacy `max_subtasks_per_breakdown` key. |
| `tool_timeouts` | Not implemented (harness moved to its repository): parsed and ignored. Previously per-tool dispatch timeouts (`"default"`, `"30s"`, `"1m"`). |
| `tool_retries` | Not implemented (harness moved to its repository): parsed and ignored. Previously transient failure retries with exponential backoff + jitter. |

Load refuses the removed legacy keys under `queue`: `legacy.max_breakdown_depth`, `legacy.max_subtasks_per_breakdown`, `legacy.preflight_score`, `legacy.reject_score` and `legacy.max_description_len`. The error names the replacement key, or says to delete the key when none exists. Viper alone would ignore them without a word.

## AI usage

| Key | Notes |
| --- | --- |
| `ai_usage.retention_days` | Delete `ai_calls` and `tool_calls` rows older than this many days. `0` (default) keeps them forever; a negative value fails config load. The daemon prunes at start and every 6 hours. See [ai-usage-report.md](ai-usage-report.md). |

## Plugins

The former top-level `plugins` configuration is removed and fails at load. External ACP agents manage their own extensions.
