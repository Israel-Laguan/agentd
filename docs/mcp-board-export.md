# MCP Board Export

agentd exposes its kanban board over the [Model Context Protocol](https://modelcontextprotocol.io/), allowing external agents (Claude Code, Cline, etc.) to act as workers behind agentd's control plane.

## Invariant

**agentd owns the board; external agents are workers.** All write operations are routed through agentd's existing store methods, which enforce the same state machine and approval boundaries as the REST API.

## Configuration

```yaml
mcp:
  enabled: false
  transport: stdio     # "stdio", "http", or "both"
  http_addr: "127.0.0.1:0"
```

| Key | Default | Description |
|-----|---------|-------------|
| `mcp.enabled` | `false` | Enable the MCP board-export server |
| `mcp.transport` | `stdio` | Transport: `stdio` (Claude Code/Cline), `http` (Streamable HTTP), or `both` |
| `mcp.http_addr` | `127.0.0.1:0` | **Not implemented.** The key is parsed but never read; the HTTP transport is served on `api.address`. See the note below. |

## Transports

### stdio

For Claude Code and Cline integration. The server reads from stdin and writes to stdout using newline-delimited JSON.

```json
{
  "mcpServers": {
    "agentd": {
      "command": "agentd",
      "args": ["start"]
    }
  }
}
```

### Streamable HTTP

For programmatic access. Registered at `/mcp` on the existing API server (same address as `api.address`). Stateless mode — no session tracking: no `initialize` handshake is required, and no `mcp-session-id` is issued or checked.

The transport requires `Content-Type: application/json` and an `Accept` header covering **both** `application/json` and `text/event-stream`. `Accept: application/json` on its own is rejected with 400, and so is omitting `Accept` entirely — curl's default `*/*` satisfies it, but a programmatic client that does not set it (Go's `http.Client`, for one) gets a 400.

```bash
curl -X POST http://127.0.0.1:8765/mcp \
  -H "Content-Type: application/json" \
  -H "Accept: application/json, text/event-stream" \
  -d '{"jsonrpc":"2.0","method":"tools/list","id":1}'
```

The response is an SSE stream (`text/event-stream`) carrying a single
`event: message` frame whose `data:` line is the JSON-RPC response — not a bare
JSON body.

```text
event: message
data: {"jsonrpc":"2.0","id":1,"result":{"tools":[...]}}
```

#### `mcp.http_addr` is not wired up

`mcp.http_addr` is defined in `internal/config/mcp.go` and read into the config
struct, but nothing consumes it: with `transport: http` the endpoint is served
by the API server on `api.address`. There is no separate listener and therefore
no random loopback port. Set `api.address` to control where `/mcp` is reachable,
and treat the HTTP transport as unauthenticated — it sits outside every auth
check, so anything that can reach `api.address` gets full board write access
through `board.add_comment`, `board.update_task_state` and `board.assign_task`.
Loopback binding is currently the only thing limiting that.

## Tools

### Read tools

| Tool | Description |
|------|-------------|
| `board.list_tasks` | List tasks, optionally filtered by `project_id` and `state` (both compose), paginated by `limit`/`offset` |
| `board.get_task` | Get a single task with full details and event/comment counts |
| `board.list_projects` | List all projects |
| `board.get_project` | Get a single project |
| `board.list_comments` | List comments on a task |

`board.list_tasks` takes four optional arguments:

| Argument | Default | Description |
|----------|---------|-------------|
| `project_id` | — | Scope the list to one project |
| `state` | — | Filter by task state (e.g. `COMPLETED`, `FAILED`); composes with `project_id` |
| `limit` | `200` | Page size, capped at 200 (the store's max page) |
| `offset` | `0` | Number of tasks to skip, for paging |

Both filters and both pagination arguments are honoured on every call — the
project-scoped and board-wide paths share one paginated, filter-aware store
method, so the result no longer depends on which arguments you pass. A board
with more tasks than one page is exported by paging (`limit=200&offset=0`,
then `offset=200`, …); the default `limit` of 200 returns any board of up to
200 tasks in a single call.

### Write tools (gated)

| Tool | Description |
|------|-------------|
| `board.add_comment` | Add a comment to a task (author defaults to `WORKER_AGENT`) |
| `board.update_task_state` | Transition a task state (enforces valid transitions) |
| `board.assign_task` | Assign a task to an agent |

All write tools go through the same `KanbanStore` methods as the REST API — state machine validation, optimistic concurrency, and approval boundaries are preserved.

## Response format

Every tool result is a JSON-RPC `result` whose payload is a JSON **string** in
`content[0].text`, with the same value parsed and repeated as
`structuredContent`. A client has to parse the text block; `structuredContent`
is the already-parsed copy.

```json
{
  "jsonrpc": "2.0",
  "id": 1,
  "result": {
    "content": [{ "type": "text", "text": "[\n  {\n    \"id\": \"...\"\n  }\n]" }],
    "structuredContent": [{ "id": "..." }]
  }
}
```

| Tool | Payload (decoded from `content[0].text`) |
|------|------------------------------------------|
| `board.list_projects` | array of `{id, name, workspace_path, status}` |
| `board.get_project` | `{id, name, original_input, workspace_path, status}` |
| `board.list_tasks` | array of `{id, title, state, assignee, project_id, agent_id, depends_on}` |
| `board.get_task` | `{id, title, description, state, assignee, project_id, agent_id, depends_on, retry_count, events, comments}` |
| `board.list_comments` | array of `{id, author, body}` |
| `board.add_comment` | `{status, task_id}` |
| `board.update_task_state` | `{status, task_id, state}` |
| `board.assign_task` | `{status, task_id, assignee}` |

**The export carries no task output.** There is no result, output or
transcript field on any tool: `board.get_task` reports *counts* of events and
comments, not their bodies. An external agent that needs what a task actually
did has to read `GET /api/v1/tasks/{id}/events` (durable log) or subscribe to
the SSE stream. Treat the MCP surface as a board *state* summary.

### Errors

Two distinct failure shapes, and clients need to tell them apart:

- **Protocol error** — the call itself is wrong. A JSON-RPC `error` object,
  e.g. `-32602 invalid params` for an unknown tool name.
- **Tool error** — the call was well-formed but could not be satisfied. A
  normal 200 result with `isError: true` and the reason in
  `content[0].text`, e.g. `error: task not found`.

## Example: Claude Code integration

1. Add to your Claude Code MCP config:

```json
{
  "mcpServers": {
    "agentd": {
      "command": "agentd",
      "args": ["start", "--config", "/path/to/config.yaml"]
    }
  }
}
```

1. The agent can now list tasks, read project state, add comments, and transition tasks — all through the MCP protocol while agentd maintains board ownership.

## Driving agents over ACP

What opencode and cline did when agentd acted as their ACP client is recorded in [`acp-agents.md`](acp-agents.md). Those runs did not use this board-export server: each session attached a throwaway contract server (`report_outcome`, plus `submit_plan`, `submit_tasks` and `ask_human` for the stage comparison). One opencode run reached this server with its full board tools, and it is identified as such there.

### The per-session server (T-042)

An ACP agent never gets the daemon-wide server above. Each stage call (`worker.ACPAgent`) opens one ACP session with its own server (`mcp.NewSession`), scoped to the task:

| Tool | What it does |
| --- | --- |
| `report_outcome` | `outcome` (`completed` or `failed`), `summary`, and `result`, which must satisfy the stage's contract (`stage.Contract.Check`). An invalid report comes back to the agent as a tool error; contracts with a schema hint include that hint, and nothing is recorded. If the `result` object only lacks a `summary`, the report's own `summary` fills it, followed by the `result` as sent. A later report replaces an earlier one |
| `ask_human` | The builtin's arguments. The stage returns `needs_human` with the question and options in its output, which `handOffNeedsHuman` handles once the stage is wired (PR 07). It is final: a second question or a `report_outcome` after it is refused |
| `get_context` | The context pack agentd built, the same text the prompt carries |
| `remember` | Append 1 to 5 one-line project lessons (max 200 characters each) to agentd's curated project memory, capped at 4,000 characters (oldest entries drop whole) |
| `board.list_tasks`, `board.get_task`, `board.list_projects`, `board.get_project`, `board.list_comments` | The read tools above, limited to the task's project. A task or project of another one is not found |

No board-write tool is offered. `remember` writes project memory and, like the other session contract tools, bypasses ACP permission hooks even in read-only and no-workspace stages; those restrictions apply to workspace access. The rules around the report:

- **No outcome:** a session that ends with neither tool gets one repair prompt in the same session. If it still reports nothing, the call fails with `mcp.ErrNoOutcome`.
- **Completed is checked:** on a task flagged `requires_workspace_change`, in a stage that may write, a `completed` report needs a changed workspace: a tool call that completed and edited, deleted or moved a file, as the agent reported it in `session/update`, or a file added, modified or removed since the task's first attempt started. A command that ran is not enough, and neither is a compiled program, a tool cache or `.git/index` (B-123). Without a change the call fails with `stage.ErrUnverifiedCompletion` (`UNVERIFIED_COMPLETION`), the builtin's B-082 gate; task-level routing to a human is deferred to PR 07.
- **The run must end well:** in the execution stage, a `completed` report does not count if the prompt then ends on a limit, a refusal or a cut reply, or if an answer's `_meta` has a nonempty string in `agenth/unverified`, where agenth says why its work is not verified (any other value is ignored). The call fails with `stage.ErrUnfinishedCompletion`, which also reads `UNVERIFIED_COMPLETION`, and the task goes to a human with the reason. A `cancelled` turn is an ordinary failed attempt instead.
- **Read-only stages:** the driver refuses every write permission before the hooks, and `AgentCommand(..., readOnly)` binds the workspace read-only for the agent's own tools.
- **Planning stages:** a stage that asks no access (`create.split_task`, `create.elicit`, `create.next_phase`, `exec.work_plan`) runs read-only when it is routed to an acp agent: it may read the workspace, which is why a code task is routed to one, and every write is refused. `AccessNone` (refuse every workspace permission request, reads included) is left for a driver call made with no task workspace.

Transport: Streamable HTTP. `mcp.SessionMux` serves each session at its own random path, on one unix socket the daemon opens when a config names an `acp` agent; each run's jail binds it as `sandbox.Egress.MCPSocket`. The agent reaches it at `http://127.0.0.1:3129/mcp/<id>` through the forwarder: opencode from `session/new`, cline from its settings file, which agentd writes for each run (one session per process), since cline ignores `session/new`'s servers. No stdio command is built.

## Debug logging

Set `log_level: debug` or use `-v` to trace MCP tool calls:

```bash
agentd start -v
# or
# config.yaml: log_level: debug
```

Debug logs include `mcp: board.*` entries with task IDs and operation details.
