# Adding an ACP agent with an adapter

An adapter is a YAML file that tells agentd how to run one external agent: its command, its login, the hosts it may reach, and how it takes a model. A new agent that speaks [ACP](https://agentclientprotocol.com/) and MCP needs this file and no Go code (US-011).

opencode and cline are adapters too, built into agentd: [opencode.yaml](../internal/agent/acp/adapters/opencode.yaml) and [cline.yaml](../internal/agent/acp/adapters/cline.yaml). Start from the one closer to your agent.

## Where it goes

Put it at `<agentd home>/adapters/<name>.yaml` (by default `~/.agentd/adapters/`). The file name is the preset name:

```yaml
# ~/.agentd/adapters/my-agent.yaml
command: my-agent
args: [acp]
egress: ["api.my-agent.test:443"]
model: { reported: true }
login:
  file: .my-agent/auth.json
  entries: [my-agent]
env:
  MY_AGENT_MODEL: "{{model}}"
```

```yaml
# config.yaml
agents:
  coder: { kind: acp, preset: my-agent, model: "some/free-model" }
stages:
  exec.turn:
    default: coder
```

agentd reads the directory when it loads its config, so restart it after a change. Every file is checked, routed or not, and one bad file stops the load. These are refused:

- an unknown field, or a value the tables below do not allow;
- a file or an `adapters` directory that is a symlink;
- the name of a built-in agent;
- the `.yml` ending;
- an `adapters` directory inside `projects_dir` or `uploads_dir`, where agents or API clients write.

agentd never reads an adapter from a project workspace.

## Fields

Only `command` is required. Paths are relative to the home directory and cannot leave it.

| Field | Meaning |
| --- | --- |
| `command` | The agent's name on `PATH`, not a path. A config's `executable` overrides it |
| `binary_sibling` | Run this file, next to the one `command` resolves to. For an agent whose command is a wrapper |
| `args` | The arguments that start ACP on stdio |
| `egress` | The `host:port` list the agent may reach. No wildcards. The host's own loopback is always refused here; see `model.endpoint` |
| `auth_method` | The method id to send to ACP `authenticate`, for an agent that signs in that way |
| `model.reported` | `true` when `session/new` reports the model as its `model` option. agentd then refuses a session on another model. Set it whenever the agent supports it: some agents swap an unknown id silently |
| `model.provider` | Require models named `provider/model` with this provider. Checked at load |
| `model.endpoint` | A model server on this machine, as `host:port` on `127.0.0.1`, `[::1]` or `localhost`. The jail forwards this one address and no other port of the host. See [A model on this machine](#a-model-on-this-machine) |
| `no_usage` | `true` when the agent reports no token counts. Token budgets then do not count it |
| `mcp_from_home` | `true` when the agent reads MCP servers from its own settings file and ignores `session/new`. Write that file under `files`, with `{{mcp_url}}` |
| `login.file` | The user's login file (JSON), copied to the same path in the run's home. A config's `credentials` overrides where it is read from |
| `login.entries` | The entries to copy. The last one that exists is the selected login. Nothing else at that level is copied |
| `login.under` | The field that holds the entries. The file's other fields are copied as they are, so check they hold no secret. Without it, the entries are at the top level |
| `login.selected_field` | A field next to `under` to set to the selected entry's name |
| `seed` | Files to copy from the user's home when they exist, such as a model catalog, so their download hosts stay off `egress` |
| `files` | Files to write in the run's home. Each has a `path` and either `text` or `json` |
| `env` | The agent's variables; the jail clears all others. A value is a string, or a map that is sent as JSON |
| `tools.separator` | What joins server and tool when the agent names an MCP tool: `_`, `__` (the default), `-`, `.`, `/` or `:` |
| `tools.path_fields`, `tools.content_fields`, `tools.command_fields` | Input fields that hold a file path, a write's content or a shell command, besides the ones agentd knows |
| `quota_errors` | Texts that mean the provider refused for quota, in any case, besides the ones agentd knows. The task then [waits](#when-the-agents-provider-is-not-available) instead of failing |

String values in `args`, `files` and `env` can hold these placeholders. A value is filled in before JSON is encoded, so a model name cannot change the JSON around it.

| Placeholder | Value |
| --- | --- |
| `{{home}}` | The run's home |
| `{{model}}` | The config's `model` |
| `{{mcp_url}}` | agentd's MCP server for this session; needs `mcp_from_home` |
| `{{model_url}}` | Where the jail serves `model.endpoint`, such as `http://127.0.0.1:3130`; needs `model.endpoint` |
| `{{login}}` | The selected login entry; needs `login` |

## A model on this machine

The jail has its own loopback, so an agent in it cannot reach `127.0.0.1:8080` on the host. `model.endpoint` forwards that one address into the jail over plain HTTP. The agent must use `{{model_url}}`, not the address you declared.

This adapter runs opencode on a local [llama.cpp](llamacpp-quickstart.md) server. **It has not been run with a real model yet** (T-073): tests cover the forwarding and check that the file loads, not whether a local model can do the work, or whether opencode starts offline with this provider.

```yaml
# ~/.agentd/adapters/opencode-local.yaml
command: opencode
args: [acp]
model: { reported: true, provider: local, endpoint: "127.0.0.1:8080" }
seed: [.cache/opencode/models.json, .cache/opencode/bin/rg]
env:
  OPENCODE_CONFIG_CONTENT:
    model: "{{model}}"
    permission: { bash: ask, edit: ask }
    provider:
      local:
        npm: "@ai-sdk/openai-compatible"
        name: Local model
        options: { baseURL: "{{model_url}}/v1" }
        models: { model: { name: Local model } }
  OPENCODE_DISABLE_AUTOUPDATE: "1"
  OPENCODE_DISABLE_MODELS_FETCH: "1"
```

```yaml
# config.yaml
agents:
  coder: { kind: acp, preset: opencode-local, model: local/model }
```

`local/model` is the `model` entry under `models`; llama-server serves the one model it was started with, whatever the name. Start it with tool calling and room for opencode's long prompt, for example `llama-server -m model.gguf --jinja --ctx-size 32768 --host 127.0.0.1 --port 8080`.

Everything that server offers is open to the agent, so point `model.endpoint` at a model server only. agentd refuses to load an endpoint on its own API's port (`api.address`, however the port is spelled), because the agent could then drive the board.

## What an adapter cannot change

The jail, the permission hooks, the package-install refusal, the evidence gate, and the success-criteria and golden checks apply to every agent. No field turns one off, and no field names a script to run on the host.

- **`tools` only adds.** When a call holds a built-in field and an added one, the hooks check both. agentd's own MCP tools skip the hooks only on an exact name, whatever the separator.
- **An unreadable path is refused.** When an agent from an adapter file asks to read or change a file and agentd finds no path in the call, the call is refused with `the path is unknown`. Look for it in the task's timeline and add the field's name to `path_fields`. The built-in agents' calls still go to the hooks without a path.

## The measured quirks and their fields

| Quirk | Field |
| --- | --- |
| Binary | `command`, `binary_sibling` |
| Login | `login` |
| Egress | `egress` |
| Model | `model`, and `{{model}}` in `env`, `args` or `files` |
| Permission prompts | `env` or `files`, with the agent's own setting that makes it ask |
| agentd's MCP server | nothing for `session/new`; `mcp_from_home` and `files` for a settings file |
| Rules file | `files` with `text` |
| Tool names | `tools.separator` |
| Edit arguments | `tools.path_fields`, `content_fields`, `command_fields` |
| Usage | `no_usage` |
| Cold start | `seed` |
| Self-update | `env` |
| Quota errors | `quota_errors` |
| Background process | none needed: it dies with the jail's PID namespace |
| Prompt content | none needed: agentd sends plain text to every agent |
| Model endpoint | `egress` for hosts reached over TLS; `model.endpoint` and `{{model_url}}` for a server on this machine |

**Check that your agent asks before it acts**, with the [conformance run](agent-evaluation.md#check-a-new-agents-adapter). An agent that never asks for permission never reaches the hooks; only the jail then limits it. opencode is one until its `permission` setting is `ask`.

A quirk no field covers needs a new operation in agentd's Go code (`internal/agent/acp`), not a script.

## When the agent's provider is not available

Two kinds of error make a task wait, with no retry spent:

- **Quota or rate limit:** a `429`, "rate limit", "quota", or a text from `quota_errors`.
- **Outage while the agent works on a prompt:** a `5xx` status, a refused or reset connection, a timeout, or a model that sends nothing. The same error while the agent starts its session is an ordinary failure and spends a retry.

The task goes back to `READY` and is not started before its wait is over. The wait is stored, so a restart keeps it. The scheduler does not have to be enabled. Assigning the task to another agent ends the wait. To make that switch the agent that runs it, assign a profile whose id is the name of a `kind: acp` agent under `agents`; any other profile keeps the stage's route. The attempt after the healing ladder's `upgrade_model` step always runs on the `healing.upgrade_model` agent. A wait spends no retry, so assigning another agent does not skip that attempt.

- **Length:** 1 minute, doubled each time up to 30 minutes. If the error says how long to wait, such as `retry after 1h0m0s`, a longer time from there is used.
- **End:** at the next such error after 8 waits in a row, about 2 hours, or when the error asks for more than 24 hours, the task is `BLOCKED` with a human task. With `healing.enabled: false` it is `FAILED`. A daemon restart starts the count again.
- **Where to see it:** the `RETRY` event and the timeline's `retry` row hold the time and the error.

These errors do not count for agentd's circuit breakers. Those watch the providers agentd calls itself, so one agent's provider cannot stop the tasks of the others.
