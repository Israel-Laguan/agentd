# Provider Tool Calling

agentd keeps provider tool support conservative. A provider must keep
`SupportsChatTools` false until it has request mapping, response parsing, and
fixture tests for that provider's actual wire format.

Each backend implements `Backend.Capabilities()` in
[`internal/gateway/providers/provider.go`](../internal/gateway/providers/provider.go),
returning `Capabilities{SupportsChatTools: ...}`. Adapter defaults can be overridden
per entry via `capabilities.chat_tools` in config.

The **router** (`*routing.Router`) is the single source of truth for per-provider
`SupportsChatTools` via [`ProviderSupportsChatTools`](../internal/gateway/routing/router.go).
The startup check calls `gateway.ProviderSupportsChatTools(gw, name)`, which delegates to
the router's backend registry; there is no separate static string switch. At startup,
agentd logs `provider supports chat tools` for every provider in the order list whose
backend returns `SupportsChatTools: true`.

## Capability Matrix

| Provider | `SupportsChatTools` | Status | Notes |
| --- | --- | --- | --- |
| OpenAI | `true` | Verified | Sends OpenAI-compatible `tools` and parses `tool_calls` in provider fixture tests. The hardened single wire path. |
| Anthropic | `true` | ⚠️ Maintenance (single-turn) | **single-turn tools only — multi-turn agentic requires the proxy path** (`adapter: openai` via LiteLLM / Portkey / OpenRouter). See §[Provider Deltas — Anthropic](#anthropic) for the two defects; native fixture tests are self-referential. Bug-fix only. |
| Gemini | `true` | Verified | OpenAI-compatible endpoint via `name: gemini`, `adapter: openai` (legacy `adapter: gemini` alias is accepted). Sends `tools` and parses `tool_calls` like OpenAI. |
| Ollama | `false` | ⚠️ Maintenance | `/api/chat` supports a `tools` field and returns `message.tool_calls`, but support depends on server and model behavior. Native adapter is bug-fix only; use the proxy path for agentic tools. |
| llama.cpp | `false` | Frozen (openai-compatible) | OpenAI-style function calling depends on runtime setup such as `llama-server --jinja`, chat templates, and model support; runtime capability gating is **available** as an opt-in probe (M17 — `options.probe_tools: true`; see §[llama.cpp](#llamacpp)). Uses `adapter: openai` when available, so it rides the hardened path. |
| AI Horde | `false` | ⚠️ Maintenance | The current provider uses async text generation with prompt and Kobold-style generation parameters, not a chat tool-call contract. Native adapter is bug-fix only; not tool-capable. |

> ⚠️ **Maintenance-mode providers** — native `anthropic`, `ollama`, and `horde` adapters
> are **bug-fix only** as of Milestone 13 (see [LLM connector strategy](llm-connector-strategy.md#provider-status-corrected)).
> They are retained for the zero-dependency promise and direct-path use, but **do not**
> receive new features or tool-path fixes. For agentic tool calling, add a `gateway.providers`
> entry with `adapter: openai` pointing at the OpenAI-compatible endpoint exposed by a
> managed proxy (LiteLLM / Portkey / OpenRouter) or the provider directly.

## Provider Deltas

### Anthropic

> ⚠️ **Maintenance mode (single-turn tools only).** The native `anthropic` adapter is
> bug-fix only. The agentic inner loop needs multi-turn tool round-tripping, which is
> **broken** today — use the proxy path (`adapter: openai` via LiteLLM / Portkey /
> OpenRouter) for agentic tool calling. See [LLM connector strategy](llm-connector-strategy.md#provider-status-corrected).

The adapter maps `AIRequest.Tools` to Messages API `tools` (`name`, `description`,
`input_schema`) and parses response `content` blocks with `type: "tool_use"` into
`AIResponse.ToolCalls`, serializing the block `input` object into
`ToolCallFunction.Arguments`; text blocks remain normal response content. This works
for a **single** request/response turn only. The multi-turn loop is broken in two
concrete places (`internal/gateway/providers/anthropic.go`):

1. **Response parsing** — `anthropicContentBlock` expects a *nested* `tool_use` object
   (field `ToolUse` with `json:"tool_use"`), but Anthropic's Messages API returns
   *flat* `tool_use` blocks (`{"type":"tool_use","id":"...","name":"...","input":{...}}`).
   On a real response the nested field is never populated, so `ToolCalls` ends up empty.
2. **Request building** — `splitSystemMessages` flattens every `PromptMessage` to
   `{role, content}`, dropping assistant `ToolCalls` and the tool-role `ToolCallID`.
   Anthropic requires `tool_result` content blocks inside the prior `user` message and
   matching `tool_use` blocks in the assistant message, so a second turn can never carry
   the prior tool result back.

Fixture tests in `anthropic_test.go` marshal the app's own `anthropicResponse` struct
(producing nested JSON), so they are **self-referential** and do not catch defect #1.
Fixing the round-trip is out of scope for this docs-only milestone; until then the
managed proxy path is the supported route for agentic tool calling.

### Ollama

> ⚠️ **Maintenance mode.** The native `ollama` adapter is bug-fix only. `/api/chat`
> supports a `tools` field, but agentic tool calling is not validated against this
> adapter — use the proxy path (`adapter: openai` via LiteLLM / Portkey / OpenRouter)
> for agentic tool calling. See [LLM connector strategy](llm-connector-strategy.md#provider-status-corrected).

The current provider uses native `/api/chat`, not OpenAI-compatible
`/v1/chat/completions`. Native chat accepts OpenAI-like `tools` objects with
`type: "function"` and `function.parameters`.

Parse `message.tool_calls[].function.name` and object `arguments`; synthesize
stable call IDs if Ollama omits them. Keep `SupportsChatTools` false until
fixture tests cover passthrough, parsing, and version/model gating.

### llama.cpp

The provider targets `/v1/chat/completions`, but function calling is only a
valid claim for known-compatible server startup and model/template combinations
(e.g. `llama-server --jinja` with a tool-capable model). Runtime capability
detection should come before flipping the provider flag.

**Runtime capability probe (opt-in).** Instead of relying on the static
`SupportsChatTools: false` default, enable `options: { probe_tools: true }` on
the `llamacpp` provider entry. At startup, `Router.RunToolProbes`
(`internal/gateway/routing/router.go`, wired from `cmd/agentd/wiring.go`) asks
every backend that implements `providers.ToolProber` to probe itself. The
llama.cpp adapter sends one minimal tool-calling request, caches the verdict in
`effectiveTools`, and refines the effective `SupportsChatTools` for that entry;
network/parse failures are logged and cache `effectiveTools = false` so `Capabilities()` reports "not supported" instead of falling back to the configured value. The probe is
self-gating (no traffic unless `probe_tools: true`), idempotent, and never
errors. See `internal/gateway/providers/llamacpp.go` (`ProbeTools`) and the
`TestLlamaCpp_ProbeTools_*` suite.

**Agentic recipe (known-good setup).** For a tool-capable model served with
`llama-server --jinja`, opt into agentic tool calling explicitly:

```yaml
gateway:
  providers:
    - name: llamacpp
      adapter: llamacpp
      base_url: "http://127.0.0.1:8080"
      model: "<tool-capable-model>"
      capabilities: { chat_tools: false }
      options:
        probe_tools: true   # optional: refine the flag with a one-time startup probe
  order: [llamacpp]
```

OpenAI-compatible responses can include `tool_calls`; some templates and generic
handlers may have partial behavior, and parallel calls are opt-in. Without a
verified setup, leave `SupportsChatTools` at its `false` default. A profile that names
the provider is then refused on create and patch (see the AgenticMode Gate below).
Use `tools/diag/llm-smoke.sh` (M16) to certify a given `llama-server` +
model combination before enabling `chat_tools`/`probe_tools`.

### AI Horde

> ⚠️ **Maintenance mode.** The native `horde` adapter is bug-fix only and async
> text-only; it is not tool-capable. Use the proxy path for agentic tool calling.
> See [LLM connector strategy](llm-connector-strategy.md#provider-status-corrected).

The provider targets `/v2/generate/text/async`. The documented request model is
prompt plus generation parameters, and status returns generated text rather than
structured chat messages or tool-call objects.

Keep `SupportsChatTools` false unless Horde adds a tool-call-capable API or this
provider switches to a tested proxy with an explicit contract.

## AgenticMode Gate

`SupportsChatTools` is checked in two independent places:

**Path A — Router (frontdesk tool calls):** When a client sends `tools` on
`POST /v1/chat/completions`, the router checks `ProviderSupportsChatTools` to decide whether
to forward tool definitions to the provider. This is the only gate for the Frontdesk planning
flow.

**Path B — Agent profiles:** The API sets `AgenticMode: true` on every new profile and refuses `false`.

- **On create and patch,** the API rejects a profile whose provider returns
  `SupportsChatTools: false`, with `agentic profile's provider cannot call tools`. A profile
  without a provider uses the gateway cascade, and passes when any backend in it supports tools.
- **At startup,** `agentd start` logs an error for each stored profile that would be rejected.
  It does not stop.

So no provider listed as `SupportsChatTools: false` in the Capability Matrix above can be named
in a new or changed profile.

The worker does not check this when it runs a task. It hands the task to the external agent that
the `exec.turn` route names (see [acp-presets.md](acp-presets.md)), and that agent calls its own
model. A task that needs an agent and has no such route goes to `FAILED_REQUIRES_HUMAN` with
`no ACP route for exec.turn`.

> ⚠️ **Note on Anthropic.** The native `anthropic` adapter returns `SupportsChatTools: true`,
> so a profile may name it, but its **multi-turn** tool round-trip is broken (see
> §[Provider Deltas — Anthropic](#anthropic)): it cannot carry a `tool_result` back. A caller
> that needs more than one tool turn through the gateway must use LiteLLM / Portkey / OpenRouter
> with `adapter: openai` (the **managed path** — see
> [LLM connector strategy](llm-connector-strategy.md)).

agentd no longer has the builtin inner loop: it drives external agents, as described in
[harness-extraction.md](harness-extraction.md). The [old harness page](https://github.com/Israel-Laguan/agenth/blob/dd8b152/docs/agentic-harness.md)
is a historical snapshot of that loop's specification, its sandbox model, and what the API and
the worker did for each `AgenticMode` and provider.

## Sources

Checked on 2026-05-12:

- Anthropic tool use overview: https://docs.anthropic.com/en/docs/agents-and-tools/tool-use/overview
- Anthropic Messages API tools field: https://docs.anthropic.com/en/api/messages
- Ollama chat API: https://docs.ollama.com/api/chat
- Ollama tool calling guide: https://docs.ollama.com/capabilities/tool-calling
- llama.cpp function calling notes: https://github.com/ggml-org/llama.cpp/blob/master/docs/function-calling.md
- AI Horde SDK text async request model: https://horde-sdk.readthedocs.io/en/stable/horde_sdk/ai_horde_api/apimodels/generate/text/_async/
