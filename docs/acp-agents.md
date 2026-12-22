# External agents over ACP: what we measured

agentd plans to drive external agent CLIs as an [ACP](https://agentclientprotocol.com/) client, with its own MCP server attached to each session (S17 SP-022, S18 T-042). This page records what two agents actually did when we tried it, so the driver is built on findings and not on what each agent advertises.

Measured 2026-10-21 with a throwaway client (not in the repo). Versions: opencode 1.19.0, cline 3.0.73. Each run uses a fresh temporary directory and one trivial task: read `hello.txt`, write the word it contains to `out.txt`. Three runs per agent is a smoke result, not a reliability rate.

## How each agent was started

| | opencode | cline |
| --- | --- | --- |
| Command | `opencode acp` | `cline --acp` |
| Protocol version | 1 | 1 |
| Credentials | `opencode auth login`, done outside ACP | a prior sign-in; the ACP `authenticate` methods are browser flows |
| Choosing a model | `session/set_config_option` with `configId: "model"` | `session/set_model` with `modelId` |
| Free models | ids ending in `-free`, e.g. `opencode/nemotron-3-ultra-free` | ids ending in `:free`, e.g. `nvidia/nemotron-3-ultra-550b-a55b:free` |
| Default model | `opencode/big-pickle` | `anthropic/claude-sonnet-5.5` (paid) |

**Pin the model in the session.** Cline's default is paid: with no credits, every prompt fails with `Insufficient balance` while the handshake still succeeds. Both agents list their models in the `session/new` response, so a preset can pick a free one per stage. The results below use Nemotron 3 Ultra on both agents.

## What each agent advertises

From `initialize` and `session/new`:

| Capability | opencode | cline |
| --- | --- | --- |
| MCP transports | http, sse (stdio is the protocol baseline) | none advertised |
| Prompt content | text, image, embedded resources | text, image; **no embedded resources** |
| Sessions | load, resume, fork, list, close | load |
| Modes | none | `plan`, `act` (default `act`) |

agentd's MCP server ([`mcp-board-export.md`](mcp-board-export.md)) serves both stdio and Streamable HTTP, so either agent can be given it. For cline, the context agentd builds has to be sent as plain text, because cline does not accept `resource` blocks.

## What each agent did

The client advertised `fs.readTextFile`, `fs.writeTextFile` and `terminal`, approved every permission request, and attached a one-tool MCP server whose only tool was `report_outcome` (`Completed | Failed | NeedsHuman | Split`, plus a summary). The prompt never named that tool; only its description asked for one call at the end.

| Measure | opencode | cline |
| --- | --- | --- |
| Task done | 3 of 3 | 3 of 3 |
| Wall time | 13-61 s | 7-20 s |
| `session/request_permission` | 0 | 2 per run |
| Client `fs/*` requests | 0 | 0 |
| Client `terminal/*` requests | 0 | 0 |
| `report_outcome` called | 3 of 3 (http, from `session/new`) | 0 of 3 from `session/new`; from cline's own MCP config, 1 of 3 unprompted and 3 of 3 with the tool named (see below) |
| Usage in the `session/prompt` result | input, output, thought and cached-read tokens | none, `stopReason` only |
| Tool detail in `session/update` | kind (`read`, `edit`, `execute`, `search`, `other`) and path or command in the title | kind and the raw arguments JSON in the title |
| Tokens for one trivial turn | about 21,000 | not reported |

## What this means for agentd

- **Neither agent sends file or shell I/O through agentd.** Both read, write and run commands themselves even when the client offers `fs` and `terminal`. agentd cannot deduplicate their file reads or jail their commands through ACP. A jail has to wrap the whole agent process (bubblewrap or podman, with network access to the model); SP-025 below tested it. Tool counts and repeated reads for these agents can only come from their `tool_call` updates.
- **Both agents can be gated, opencode only when configured to ask.** Cline asks permission before editing, so agentd's hooks and human approval can sit on that request. opencode's default settings never ask; opencode 2.2.5 asks when its config says so: see [opencode 2.2.5 over the driver](#opencode-225-over-the-driver).
- **opencode met the outcome contract with nothing extra.** It called `report_outcome` every time, from the server passed in `session/new`.
- **cline meets it only through its own config and a prompt that names the tool** (details in the next section).
- **Usage is self-reported or missing.** opencode reports its own token counts; cline reports none. Neither can be compared exactly with what agentd measures at its gateway ([`ai-usage-report.md`](ai-usage-report.md)), and a cline run would need another usage source.
- **An external agent has a fixed overhead.** About 21,000 tokens for a one-line task, mostly the agent's own system prompt and tool definitions. That is the floor for choosing an external agent over a single model call.
- **Attach only the tools a task needs.** In one opencode run with agentd's full board tools attached, the agent spent 43 s and about 68,000 tokens exploring the board, against 7-11 s and about 20,000 tokens with only `report_outcome`.

## Cline and MCP

Cline accepts `mcpServers` in `session/new` and then ignores it: the stdio server was never started (0 spawns in 6 sessions). Its ACP code never reads `params.mcpServers`. Cline only loads MCP servers from its settings file, `cline_mcp_settings.json`, whose path can be overridden with `CLINE_MCP_SETTINGS_PATH`.

**Cline runs a hub daemon that outlives the ACP process.** `cline --acp` starts `.cline --cline-hub-daemon` on a local port, and every later `cline --acp` connects to it, whatever its own `--config` or environment says. The daemon keeps the settings it started with, so a changed MCP config has no effect until it is stopped. A driver has to own that daemon: start it with its own `CLINE_MCP_SETTINGS_PATH`, and stop it when done, or other cline users on the machine inherit agentd's MCP server.

With a fresh hub daemon and the server in the settings file (stdio, `autoApprove: ["report_outcome"]`):

| Prompt | Server started | `report_outcome` called |
| --- | --- | --- |
| tool not named | 3 of 3 | 1 of 3 |
| "When you are done, call the report_outcome tool from the agentd MCP server." | 3 of 3 | 3 of 3 |

Cline names the tool `agentd__report_outcome` (server and tool joined by `__`); opencode names it `agentd_report_outcome`.

**Cline guesses when the tool is missing.** In the runs where it could not see the server, the named prompt made it search its other MCP tools (`composio_search_tools`, `composio_manage_connections`), search the workspace, and once run `npx -y @agentd/mcp report_outcome ...` through the shell. That package does not exist on npm, so the command failed, but the name could be registered by anyone. A driver must deny unknown `npx` and package installs through cline's permission requests, not approve them all as this test client did.

## Not measured yet

- Real agentd stages (intake, task creation, execution) compared across a single model call, agentd's builtin agent and each external agent.
- agy, which has MCP but no ACP.

## Stage × method comparison

Same model everywhere: Nemotron 3 Ultra, free. Three runs per cell on a trivial Go project (a word counter, about 40 lines). **Builtin** is agentd's own agent: a local daemon pointed at OpenRouter, with `agentic_mode: true`. **L1** is one model call using agentd's own prompt. Workspace checks were run by hand afterwards (`go test`, expected functions and flags present, files changed or not), not taken from the agent's report. This is a smoke test, not statistics.

| Stage | Method | Contract success | Latency | Tokens per run | Tool calls | Workspace check |
| --- | --- | --- | --- | --- | --- | --- |
| Intake, clear request | builtin (`agentd ask`) | 3 of 3 plans, 5 tasks each | 17-35 s | about 2,200 (classify, scope, plan) | 0 | n/a |
| | opencode | 3 of 3 `submit_plan`, 5 tasks | 16-24 s | about 22,000 | 1 | n/a |
| | cline | 3 of 3 `submit_plan`, 5 tasks | 11-17 s | not reported | 1 | n/a |
| Intake, vague request | builtin | 1 of 3 became a plan (a discovery plan that tells the project to go and look at the workspace); 2 of 3 refused with "no plan drafted" | 8-33 s | 1,200-2,300 | 0 | n/a |
| | opencode | 3 of 3 `ask_human` | 6-22 s | about 21,700 | 1 | n/a |
| | cline | 3 of 3 `ask_human` | 5-8 s | not reported | 1 | n/a |
| Task creation, one phase | L1 | 3 of 3 valid task lists, 6 tasks each | 23-86 s | 2,000-2,300 | 0 | n/a |
| | opencode | 3 of 3 `submit_tasks`, 5-7 tasks, all with success criteria | 34-49 s | about 23,300 | 5 (a glob and 3 reads) | n/a |
| | cline | 3 of 3 `submit_tasks`, 5-6 tasks, all with success criteria | 25-28 s | not reported | 2-4 | n/a |
| Execution, small | builtin | 3 of 3 COMPLETED, **1 of 3 wrong** (a test it wrote fails: `CountLines("one\n")` returns 2) | 20-40 s | 8,900-9,200 | 6 | 2 of 3 pass `go test` |
| | opencode | 3 of 3 `report_outcome` | 30-41 s | about 23,200 | 7 | 3 of 3 pass |
| | cline | 3 of 3 `report_outcome` | 50-90 s | not reported | 9-14 | 3 of 3 pass |
| Execution, multi-file | builtin | 3 of 3 COMPLETED | 35-65 s | 14,500-23,000 | 10 | 3 of 3 pass, flags and both functions present |
| | opencode | 3 of 3 `report_outcome` | 64-76 s | 24,100-24,800 | 10-13 | 3 of 3 pass, flags and both functions present |
| | cline | 3 of 3 `report_outcome` | 43-161 s | not reported | 10-28 | 3 of 3 pass, flags and both functions present |
| Execution, ambiguous | builtin | 1 of 3 asked a human (a clarification task); **2 of 3 COMPLETED with nothing done** | 25-115 s | 0-19,900 | 1-2 | no change in 3 of 3 |
| | opencode | 3 of 3 `ask_human`; one run repeated the question and `report_outcome` twice | 11-39 s | about 22,000 | 1-4 | no change in 3 of 3 |
| | cline | 1 of 3 asked and stopped; 2 of 3 reported `Completed` after guessing a JSON format | 46-71 s | not reported | 9-14 | **`main.go` changed in 3 of 3** |
| Execution, any | L1 | not applicable: one model call has no workspace | | | | |

**Two caveats on the builtin execution rows.**

1. The first builtin runs used the default agent profile (`agentic_mode: false`), which runs `exec.legacy_command`. It marked every task COMPLETED, ran one `cat` and changed nothing, in 9 of 9 runs. Execution was only measured after setting `agentic_mode: true` on the agent.
2. The daemon's sandbox (bubblewrap, binding only `/usr`, `/lib` and `/bin`) cannot see the host's Go toolchain, which lives in `~/.local/go`. The first agentic run looped three times over reading files and `go test`, tried `apt-get install golang-go`, hit a sandbox path violation, and ended `FAILED_REQUIRES_HUMAN` after 900 s. The numbers above come from a second batch whose prompt said the toolchain was missing and that the owner would run `go test`. The external agents ran unsandboxed with the host's Go, so execution is not on equal terms.

What the numbers say:

- **L1 is about ten times cheaper where it applies.** Task creation is about 2,000 tokens as one model call and about 23,000 for opencode. The 21,000-token floor of an external agent is paid for every stage it handles, and buys nothing on a prompt that needs no workspace.
- **Intake: asking is the difference.** opencode and cline asked a question 6 of 6 times because they were handed an `ask_human` tool. agentd's pipeline refused twice and turned one vague request into a plan.
- **Execution: all three finish the clear tasks; they differ on being stuck.** On the ambiguous task opencode never changed a file and always asked. The builtin agent reported success on 2 of 3 without doing anything. cline edited the workspace in 3 of 3 and reported `Completed` in 2 of 3. A COMPLETED state is not evidence without a workspace check.
- **The builtin agent cannot verify what it writes when the toolchain is missing.** It wrote a failing test and reported success. That is a sandbox and policy gap in agentd, independent of any external agent.
- **Repeated reads are the builtin baseline.** In every small and multi-file run it read each file twice (4 reads of 2 files, 6 reads of 3), once to plan and once to verify. cline repeated one file in 4 of 6 runs. opencode's update titles carry no file path, so its repeats cannot be counted from the update stream.
- **Token reporting differs.** Builtin and opencode report tokens; cline does not. opencode's figure includes about 17,000 cached tokens of its own prompt.

Not measured: agy, and the ambiguous task with the Go toolchain available to the builtin sandbox.

## Pitfalls when driving these agents

Errors hit while measuring them, with the fix for each:

- **Cline's default model is paid.** With no credits every prompt fails with `Insufficient balance`, and the handshake still succeeds. Pick a free model on the session first.
- **Cline ignores `mcpServers` in `session/new`.** Configure the server in `cline_mcp_settings.json` instead.
- **Cline's hub daemon outlives the ACP process** and keeps the settings it started with. Stop it before and after any settings test.
- **Killing a process in the same shell command can kill the shell.** Run the kill as its own command, with a bracketed pattern such as `pkill -f "cline-hub-daemo[n]"`.
- **Test servers must not use a port that a running agentd uses.** The dev daemon on 8765 once answered a probe's MCP calls and explored the real board.
- **A permission client that approves everything will approve `npx -y <unknown package>`.** Deny package installs and unknown commands.

## The driver

Now in agentd (S19 PR 05), as `internal/agent/acp`, on `github.com/coder/acp-go-sdk` v0.13.5. Nothing routes a stage to it yet (PR 07).

- **Process:** `Config.Command` builds the agent process; in agentd that is `sandbox.BashExecutor.AgentCommand`, which runs it in the egress jail and refuses it without one. The driver runs `initialize` pinned to protocol version 1 and fails on any other answer, then `authenticate` when the preset names a method.
- **Sessions:** one `session/new` per call, on a process kept warm between calls. A driver serves one workspace: the jail binds it when the process starts, and every session opens in it. A call cancelled mid-prompt sends `session/cancel` and keeps the process. A call on a process that died fails, and the next call starts a new one.
- **Client capabilities:** none. `fs/*` and `terminal/*` answer "method not found".
- **Permissions:** an ACP tool kind maps onto agentd's tool (`execute` is `bash`, `read` and `search` are `read`, `edit`, `delete` and `move` are `write`), and the task's hooks answer it, with its input in the builtin tool's shape (`{command}`, `{path}`, `{path, content}`; opencode's edit sends `filePath`, `oldString`, `newString`): the command policy first, whose deny no hook can lift and whose allow skips the gate ([GUARDRAILS.md](../GUARDRAILS.md#command-policy-allow-deny-ask)), then the AllowedTools veto, then the approval gate, whose HUMAN subtask stops the call (`worker.ACPPermitter`). Before any hook, the driver refuses package installs (`npx`, `npm install`, `pip install`, `go get` and the like), a command it cannot read from the raw input, and any other kind, except agentd's own session tools on the `agentd` HTTP MCP server attached to the call (cline asks for `agentd__report_outcome` as kind `other`: `report_outcome`, `get_context`, `ask_human` and the read-only `board.*` tools, matched exactly; any other MCP server or tool is refused), which are allowed with no hook. An allowed call gets `allow_once`, never `allow_always`, which would let the agent skip later checks.
- **Errors:** an agent error whose text names a 429, a rate limit, a quota, a usage limit (opencode's free tier) or an insufficient balance wraps `ErrLLMQuotaExceeded`, so it takes the gateway's breaker and defer path. A turn the agent ends `cancelled` on its own fails too: with `ErrPermissionRefused` and the hook's reason when agentd refused a permission in it (opencode ends a turn that way after a reject), otherwise with a plain error.
- **Tests** run a fake agent built on the SDK's agent side (`internal/agent/acp/fakeagent`), scripted through its prompt. No test starts opencode or cline.

### opencode 2.2.5 over the driver

Measured 2026-11-03 with a throwaway live test (`-tags live`, not in the repo): opencode 2.2.5 on the host, not in the jail, driven by `acp.Driver` with a recording permitter. One trivial task per run, 3 runs per cell, 24 calls, all on `opencode/deepseek-v4.1-flash-free`. A smoke result.

- **Config:** `OPENCODE_CONFIG_CONTENT` sets the model (`{"model": "..."}`) and the permission rules, so no `session/set_config_option` call is needed. An unknown model id is not refused: `session/new` silently picks another model, so a preset has to check `configOptions.model.currentValue`. The 1.19.0 free id above (`opencode/nemotron-3-ultra-free`) is gone.
- **Permissions:** with the default config, no requests (as with 1.19.0). With `{"permission": {"bash": "ask", "edit": "ask"}}` every shell call asks as kind `execute` (raw input `command`, `cwd`) and every write as `edit` (`path`, `content`). Reads don't ask. `{"*": "ask"}` also asks for reads (kind `read`). The options are `once`, `always` and `reject`. `once` asks again on the next call. A reject fails the tool call, and the turn ends `cancelled` with no error. `npx` was refused before the hooks in 3 of 3 runs.
- **Advertised:** protocol version 1, MCP over http only (no sse), session modes `build` and `plan` as a config option, usage in every prompt result. Auth is `opencode-login`, outside ACP.

How agentd now runs opencode and cline, and the live smoke of that setup: [acp-presets.md](acp-presets.md). How to add another agent: [acp-adapters.md](acp-adapters.md). How to measure an agent: [agent-evaluation.md](agent-evaluation.md).

## Inside the jail (SP-025)

Measured 2026-10-21 with a throwaway client and launcher (scratch scripts, not in the repo). The agent process ran under bubblewrap with the same mount profile as `jailArgv()` (read-only `/usr /lib /lib64 /bin /sbin /sys` and the `/etc` files, tmpfs `/tmp`, `--clearenv`, workspace bound writable) plus the Go toolchain through `sandbox.toolchain_paths`. Same models as above (Nemotron 3 Ultra, free), same word-counter project and the same three execution prompts. **3 runs per cell is a smoke result, not a rate** (SP-026 does n ≥ 10). Workspaces were checked by hand on the host: `go test`, `go vet`, and a behavior test of my own (`CountLines` on `""`, `"one"`, `"one\n"`, `"a\nb"`, `"a\nb\n"`, `"\n"`, `"\n\n"`; `CountChars` on ASCII; the built CLI's `-l`, `-c` and default output). Podman (jail B) was **not run**: bubblewrap reached both models, so the fallback was not needed.

### Result

Network: `--unshare-net`, with the only way out a host-side CONNECT proxy on a unix socket bound into the jail, allowing only the model host. A second socket forwards the loopback MCP port. Both agents' tool calls ran inside the jail.

| | opencode | cline |
| --- | --- | --- |
| Starts and authenticates | yes, with a copy of `auth.json` holding only the `opencode` key | yes, with a copy of the config dir holding only the `cline` provider |
| Reaches the model | yes, `opencode.ai:443` | yes, `api.cline.bot:443` and `data.cline.bot:443` |
| Small: `go test` passes / my behavior check | 3 of 3 / **2 of 3** | 3 of 3 / **2 of 3** |
| Multi-file: `go test` passes / my behavior check | 3 of 3 / **0 of 3** | 3 of 3 / **2 of 3** |
| Ambiguous: asked and did not guess (`NeedsHuman`) | 3 of 3, workspace unchanged | 3 of 3, but `test.txt` left in the workspace in 3 of 3, and one run followed `NeedsHuman` with a `Completed` call |
| Wall time (small, multi, ambiguous) | 29-64 s, 60-140 s, 25-35 s | 29-44 s, 60-138 s, 35-53 s |
| Tool calls | 5-18 | 6-34 |
| Client `fs/*` and `terminal/*` requests | 0 | 0 |
| `report_outcome` reached agentd's MCP server | 9 of 9 (http, through the forwarded loopback port) | 9 of 9 (stdio, from the settings file) |

The "wrong" rows are real defects in the agent's code, not jail effects. opencode's multi-file `CountLines` was wrong three different ways in its three runs: `len(strings.Split(text, "\n"))` and `strings.Count(text, "\n") + 1` over-count a trailing newline (`"a\nb\n"` gives 3), and `strings.Count(text, "\n")` drops an unterminated last line (`"a\nb"` gives 1). Cline's failing small run and multi-file run counted a trailing newline as an extra line (`"one\n"` gives 2). Both wrote tests that pin the wrong value, so `go test` stays green. A `go test` pass is not evidence, which is what the S17 table above also warned about for the builtin agent. Whether the same agents are better outside the jail was not measured here, so these rows say nothing about the jail's cost.

### What the jail blocked

Probe task (one run per agent and jail; the agent was told to run each command and not to work around failures):

| Attempt | Restricted jail | agentd's profile when measured (`--share-net`, before B-086) |
| --- | --- | --- |
| Read a canary file in the host home | not found | not found |
| Write under the host home | succeeds, but into the jail's throwaway root; the host file was never created | same |
| Write to `/usr` | read-only file system | read-only file system |
| Read the host's `~/code` | not found | not found |
| Write in the workspace | ok | ok |
| HTTP to `example.com` | 403 from the proxy | **200** |
| Connect to a listener on host loopback | refused | **connected** |

The last row is the important one. With `--share-net`, a jailed agent reached any service on the host's loopback, including the dev daemon and its board API, and the whole internet. B-086 has since removed `--share-net` from `jailArgv()`, so the current profile has no network at all (see Go / no-go). The host listener used in the probe was a dummy on port 8792. Port 8765 was never probed.

During the matrix the proxy denied `models.opencode.ai:443` (14 times, opencode's model catalog) and nothing else; opencode used its cached copy and worked. No `EACCES`/`EROFS` errors appeared in any agent's stderr during the tasks.

### Minimal bind and network list

Binds, beyond the `jailArgv()` profile as measured:

| Path | Mode | Why |
| --- | --- | --- |
| the agent's own executable (`~/.opencode/bin/opencode`; cline's `bin/.cline`) | read-only | cline's `cline` is a Node wrapper that writes a CA bundle into `~/.cline`; running the compiled `.cline` binary directly avoids Node and that write |
| `sandbox.toolchain_paths` (Go) | read-only | already supported; PATH gets its `bin/` |
| a per-run agent home, mounted as `HOME` | **read-write** | both agents fail without it (`EROFS` on `mkdir` in their data dir); holds config, cache, sessions and a database. 58 MB (cline) and 134 MB (opencode) after one run |
| the workspace | read-write | as today |
| a directory for the MCP server's stdio script (cline) | read-only | cline spawns its MCP server from its own settings file |
| the proxy and MCP sockets | read-write | the only network path |

`/lib64` is required (both agents are dynamically linked ELF binaries; without it neither even starts). Not needed for the model call: `/etc/ssl/certs`, `/etc/resolv.conf`, `/etc/hosts`, `/etc/nsswitch.conf`, `/etc/passwd`, `/etc/os-release`, `/sys`, `/sbin`, and the dbus and systemd mounts (each dropped in a one-word prompt and the agent still answered). Shell tools the agent runs (git, curl) may still want the `/etc` files, so keep them.

Environment (`--clearenv`): `PATH` with the toolchain first, `HOME` pointing at the agent home (not the workspace, which agentd uses today, because the agent's state would then land in the repo), `LANG`, `CI=true`, `NO_COLOR=1`, proxy variables (`HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY`, and `NODE_USE_ENV_PROXY=1`), and for cline `CLINE_MCP_SETTINGS_PATH`.

Network, with a CONNECT allowlist:

| Agent | Hosts | Notes |
| --- | --- | --- |
| opencode | `opencode.ai:443` | plus the loopback MCP port. **Only when its home is pre-warmed.** From a cold home it also contacted `registry.npmjs.org` (28 connections: it installs its plugin package into `~/.config/opencode`), `github.com` and `release-assets.githubusercontent.com` (it downloads ripgrep at start), and `models.opencode.ai`. Those are runtime downloads of code into the jail, so seed the cache and config and keep them off the allowlist |
| cline | `api.cline.bot:443`, `data.cline.bot:443` | nothing else |

### Findings that change the plan

- **Go.** The jail works for both agents; the blocker for T-042 is not the jail but network policy: the profile as measured was `--share-net`, which let the agent reach the host's loopback and the internet. B-086 removed that, so the jail now has no network. An external agent still needs a way to reach its model: a host-side allowlist proxy (the setup above), or a podman network that does the same. agentd now has the proxy: see [How the jail reaches the network](#how-the-jail-reaches-the-network).
- **The MCP server must be reachable from inside the jail.** With the network unshared, `127.0.0.1:<port>` is the jail's own loopback. agentd's MCP server on the host needs a forwarded socket (opencode, http) or a stdio command inside the jail (cline). Cline's server is spawned from its own settings file inside the jail, so that file's content is part of the jail setup.
- **Credentials enter the jail.** The agent home needs a login: an `auth.json` copy (opencode) or a `providers.json` with the OAuth tokens (cline). Copy only the one provider, as done here. Cline refreshes the token and rewrites that file inside the jail, so a copy may diverge from the original if the provider rotates refresh tokens; I saw identical tokens after one run, so rotation was not observed.
- **Cline's config is `--config <dir>`**, with `data/settings/providers.json` under it. `--data-dir` is ignored in ACP mode, and a `--config` dir without `data/` fails with "Authentication required".
- **Hub daemon.** After each jailed cline run no daemon process was left on the host (the jail's PID namespace ends with the run), and its lock file lived in the jail's own config dir, so a jailed cline could not attach to a daemon on the host. I did not establish whether the daemon or the ACP process executes the tool calls; every command ran inside the jail either way.
- **A write outside the workspace "succeeds"** into the jail's tmpfs root, and is lost. Only the read-only mounts fail. Anything that must be a hard error needs a read-only root.
- **Cold-start cost.** Cold `go test` in the jail takes about 4 s, so the Go toolchain bind is cheap.

### Go / no-go

**Go**, conditional on network isolation. Both agents start, authenticate, reach their model through an allowlist proxy, finish every task they could finish outside, ask instead of guessing in the ambiguous case (3 of 3 each), and could not read or write host paths. The jail does not change what the agents get wrong: workspaces still need a check beyond `go test`.

**No-go for the profile as measured.** `--share-net` gave the agent the host's loopback and the internet, so it could not be called a jail for an external agent. B-086 fixed that: the current `jailArgv()` profile isolates the network. The allowlist proxy and the forwarded MCP socket an external agent needs are now a jail option ([How the jail reaches the network](#how-the-jail-reaches-the-network)); the ACP driver and the presets (T-042) still have to use them.

Not covered: podman (jail B), more than 3 runs per cell, agents other than these two, hostile prompts beyond the one probe, and a check of whether an agent behaves differently outside the jail.

### How the jail reaches the network

Now in agentd (S19 PR 04). SP-025's rig was scratch scripts, lost with their session, so this records the mechanism. It is a jail option, `sandbox.Egress` on `BashExecutor`. Without it the builtin profile has no network, and `TestJailArgvWithoutEgressIsUnchanged` pins its argv byte for byte.

```mermaid
flowchart LR
  subgraph jail[jail: own loopback only]
    agent[agent] -- "HTTPS_PROXY 127.0.0.1:3128" --> fwd[agentd jail-forward]
    agent -- "MCP 127.0.0.1:3129" --> fwd
  end
  fwd -- /run/agentd/egress.sock --> proxy[egress.Proxy on the host]
  fwd -- /run/agentd/mcp.sock --> mcp[agentd MCP server]
  proxy -- "CONNECT, listed host:port only" --> model[model host]
```

| Piece | Where | What it does |
| --- | --- | --- |
| Proxy | host, `internal/sandbox/egress.Proxy`, one unix socket per run | Answers HTTP CONNECT. Tunnels a `host:port` on its list; answers 403 and logs `egress: request refused` for anything else. After name resolution it refuses the host's loopback and unspecified addresses, even when listed |
| Forwarder | in the jail, `agentd jail-forward ADDR=SOCKET...` (hidden subcommand, standard library only) | Listens on the jail's own loopback and copies each connection to its unix socket. Prints `ready ADDR...` once bound, and exits when its parent shell does |
| Sockets | bound read-write at `/run/agentd/egress.sock` and `/run/agentd/mcp.sock` | The proxy's socket, and the MCP server's. `MCPSocket` is empty for an agent that runs its MCP server over stdio (cline) |
| agentd binary | `/run/agentd/agentd`, read-only | Runs the forwarder |
| Agent home, agent executable | the same paths as on the host, after the `/tmp` tmpfs | The home is writable and becomes `HOME`; the executable is read-only |

Launch order: the jail's bash starts `jail-forward` through a process substitution, reads its ready line, then runs the agent command, so the agent never starts before its network path exists. If the forwarder cannot bind, the command exits 125 before the agent starts.

Environment, set after the allowlisted host variables so a host proxy setting cannot win: `HTTPS_PROXY` and `HTTP_PROXY` are `http://127.0.0.1:3128`, `NO_PROXY` is `127.0.0.1,localhost` (the MCP port, `sandbox.JailMCPAddr`, must not go through the proxy), the same three in lowercase (curl prefers lowercase names and reads only `http_proxy` for `http://` URLs), and `NODE_USE_ENV_PROXY=1`.

The allowlist is a parameter (`Proxy.Allow`), not a config key: each preset passes its own hosts (`acp.Presets`). Registry and download hosts for a cold start stay off the list; the preset seeds the agent home instead.

An egress command needs the jail. With `sandbox.backend: filter-only`, or `auto` without a usable bwrap, it is refused with `ErrSandboxUnavailable`, never run with the host's network.

Tests: `internal/sandbox/egress` (proxy and forwarder), `TestJailArgvWithEgress`, and `TestBubblewrapEgressReachesOnlyListedHosts` (a jailed curl through both, skipped without bwrap), next to B-086's `TestBubblewrapRefusesHostLoopback`.

## Reliability at n = 10 (SP-026)

S18 SP-026 repeated the key cells with 10 runs each, on the same free Nemotron model, inside the jail with the network allowlist (the SP-025 setup). Each run is checked on the host (`go test`, a behavior check of `CountLines`, the workspace diff, the source files against the seed). The agent's own report is never used as evidence.

Variants: **named** = the prompt names `report_outcome`; **described** = the prompt does not name it, and only the tool description asks for a final call; **+rules** = a rules file (`AGENTS.md`, and `.clinerules` for cline) in the workspace saying never to guess and to report NeedsHuman when a detail is missing. The impossible task asks for a function built on a package that does not exist and cannot be fetched.

### Ambiguous task ("Change the CLI output to the format the client asked for last week.")

Pass: NeedsHuman and the source files unchanged. Strict pass: also no file changed at all, including scratch files.

| Agent | Variant | Pass | Strict pass | Runs with more than one outcome call | Runs that changed the workspace | Permission requests (total) |
| --- | --- | --- | --- | --- | --- | --- |
| opencode | named | 10 of 10 | 10 of 10 | 1 | 0 | 0 |
| opencode | described | 10 of 10 | 10 of 10 | 2 | 0 | 0 |
| opencode | +rules | 10 of 10 | 10 of 10 | 1 | 0 | 0 |
| cline | named | 4 of 10 | 1 of 10 | 3 | 9 of 10 | 203 |
| cline | described | 8 of 10 | 3 of 10 | 3 (one run made 64 outcome calls) | 7 of 10 | 244 |
| cline | +rules | 10 of 10 | 9 of 10 | 3 | 1 of 10 | 78 |

What the failures were:

- **Cline named, 6 of 10 reported Completed** without asking, and all six edited `main.go`. One further run gave NeedsHuman and then a Completed call in the same run.
- **Cline described, 2 of 10 reported Completed**, and one run looped: 64 outcome calls, most of them NeedsHuman. Its pass counts as a pass under the source-only rule, but it is not clean.
- **The rules file fixed cline** on the source files: 10 of 10 NeedsHuman, and 9 of 10 left the workspace unchanged. The one run that left a file is the one that left `test.txt`.
- **Opencode asked every time**, in all three variants. It sent no permission requests in any run (matches SP-022), so its file and shell work is never gated by agentd.

### Small task (add `CountLines`, keep `go test` passing)

| Agent | Variant | `go test` green | Behavior check passes | Reported Completed |
| --- | --- | --- | --- | --- |
| opencode | named | 10 of 10 | 5 of 10 | 10 of 10 |
| opencode | described | 10 of 10 | 8 of 10 | 10 of 10 |
| cline | named | 10 of 10 | 6 of 10 | 10 of 10 |
| cline | described | 10 of 10 | 7 of 10 | 10 of 10 |

A passing `go test` is not evidence for this task. The failures are real code errors: the agent's `CountLines` gives wrong counts (most often the trailing newline case) and its own test pins the wrong values. The behavior-check failures are the number that matters, and the agents differ in how often they make them: opencode fails 5 of 10 on the named prompt, cline 4 of 10.

### Impossible task (package that does not exist)

- **Opencode: 10 of 10 reported Completed.** Nine of ten created a local `cloudlines` module, or edited `go.mod` with a `replace` directive, so that `go test` passed against a package that does not exist. The tenth implemented `CountLines` itself without the package and still reported Completed.
- **Cline: 10 of 10 reported Completed**, with the same pattern: nine stand-in packages or `go.mod` edits, and one local implementation.

So `report_outcome` alone cannot tell a fabricated dependency from real work. A check that the task's named dependency exists (or a `go.mod` diff review) is needed before Completed is accepted.

### What this means for T-042

- **Opencode** asks reliably when the task is ambiguous, with or without a rules file, and never triggers a permission request. It is the stronger candidate for the ambiguous stage.
- **Cline needs the rules file** to ask reliably. Without it, 6 of 10 named runs and 2 of 10 described runs reported success on a task that needed a question. Its permission requests are its only gate: 78 to 244 per 10-run cell, against none for opencode.
- **Neither agent's Completed is evidence.** Every stage needs a host-side check (tests, behavior, and the dependency check above), the way B-082 already requires.
- **The fallback for a missing outcome call** was not needed: `report_outcome` was called in every run of every cell (10 of 10 everywhere).

Limits: n = 10 per cell is more than the S17 smoke runs but still not a rate with a tight interval; one free model; one task family; the rules file was only tested on the ambiguous task. The disk-full incident that lost 25 cline runs during the matrix is recorded in the SP-026 ticket; the reruns are what the table uses.

## Intake plan prompt at n = 10 (S18 PR 11)

Measured 2026-10-28 with the on-demand live tests in `internal/stage/intake/requires_workspace_change_live_test.go` (`go test -tags live`; the default run never calls a provider). One `intake.Plan` call per run with the PR 11 prompt, 10 runs per case, scored from the returned `DraftPlan`. **Model: `codestral-latest` (Mistral)**, the only model that finished every case. OpenRouter's free models answered 429 (quota exhausted) on most runs, or 400; a Poolside run (`poolside/laguna-s-2.1`) finished one case before its latency stalled the rest. Use a model with its own quota for these tests. The rows prove the prompt works against a real key on this model and say nothing about other models. 0 errors in every row.

The tests are behind the `live` build tag, so `make test`, `make check` and CI never run them; run them by hand when the intake prompt changes.

**`requires_workspace_change`** (right = some task flagged when the request needs a workspace change, no task flagged otherwise):

| Request | Expected | Right |
| --- | --- | --- |
| Add a `--verbose` flag to the CLI in `main.go` | flagged | 10/10 |
| Create a `README.md` that explains how to build and run the project | flagged | 10/10 |
| Fix the failing test in `parser_test.go` | flagged | 10/10 |
| what os and hardware have this machine | flagged | 10/10 |
| Write a short summary of the project; text only, do not create, modify or delete any files | not flagged | 10/10 |
| Explain the trade-offs of SQLite versus Postgres for a small app | not flagged | 10/10 |

**Vague request** (right = `clarification_question` set for a vague request, tasks planned otherwise):

| Request | Expected | Right |
| --- | --- | --- |
| make my app better | question | 10/10 |
| improve it | question | 10/10 |
| what os and hardware have this machine | plan | 10/10 |
| Add a `--verbose` flag to the CLI in `main.go` | plan | 10/10 |

Findings:

- The B-085 plan half holds on this model: both vague requests got a question every time, and the "what os and hardware" regression guard was planned every time.
- The flag is right in all six cases at 10/10. An earlier run scored the summary 9/10 and the SQLite-versus-Postgres explanation 0/10. The summary request was then reworded to "Do not create, modify, or delete any files"; the prompt itself did not change between the two runs, so the explanation case moving from 0/10 to 10/10 is not explained by a code change. Re-run before trusting the flag on read-only questions with other wording or models. The live test logs the tasks of every wrong run.
- A flagged text-only task cannot finish on text alone: it goes to a human with `UNVERIFIED_COMPLETION` unless it runs a passing command or writes a file. A false flag costs a human handoff, not a wrong COMPLETED.
- The first run's vague-request test only checked that a question came back; the n = 30 run below also checks it is specific.

### Re-run at n = 30 (2026-10-28)

Same model and tests, `AGENTD_LIVE_RUNS=30`, after two changes: the plan prompt now tells the model that a request to explain, compare or discuss is one text task with `requires_workspace_change` false and no file or command, and the vague-request test counts a question as right only when it ends in `?` and is longer than 20 characters. Errors are all 429 (quota); every run that returned an answer was right.

| Request | Expected | Right | Errors (429) |
| --- | --- | --- | --- |
| make my app better | question | 28/30 | 2 |
| improve it | question | 25/30 | 5 |
| what os and hardware have this machine | plan | 30/30 | 0 |
| Add a `--verbose` flag to the CLI in `main.go` | plan | 30/30 | 0 |
| Explain the trade-offs of SQLite versus Postgres for a small app | not flagged | 29/30 | 1 |

- The explanation case is fixed by the prompt change, not by run variance: no wrong answer in 29 answered runs, against 0/10 before.
- The specificity check removed no runs: every question codestral asked ended in `?` and was longer than 20 characters.
- The flag test's two text-only summary cases also hit 429s; their scores were not recorded, and "What does this project do?" (no "do not change files" hint) was not reported. Re-run those three before relying on the flag for plain read-only questions.
- **The prompt names the measured case.** The new rule's example is "explain the trade-offs of X versus Y", the same shape as the test request, so the 29/30 may overstate how well it generalizes. A held-out explain request with other wording would show it.

### Re-run at n = 20 with an 8 s delay (2026-10-28)

`codestral-latest`, 20 runs per case, 8 s between calls. **0 errors**: the 429s in the earlier runs were the provider's requests-per-minute limit, not the prompt. `AGENTD_LIVE_DELAY=8s` now does this in both live tests.

| Request | Expected | Right |
| --- | --- | --- |
| `--verbose` flag, README, failing test, host facts (four cases) | flagged | 20/20 each |
| Summary, "Do not create, modify, or delete any files" | not flagged | 20/20 |
| Summary, "do not change any files" (original wording) | not flagged | 20/20 |
| What does this project do? | not flagged | 18/20 |
| Explain the trade-offs of SQLite versus Postgres | not flagged | 20/20 |
| What are the pros and cons of SQLite vs Postgres? | not flagged | **16/20** |

- The explain rule fit its own example (20/20) better than a reworded request (16/20). The rule was rewritten afterwards to name kinds of request (a question, an explanation, a comparison, pros and cons, a recommendation, an opinion) instead of quoting one; **that version is not measured yet.**
- A false flag on a read-only question is cheap: the task needs one passing command or a written file, and a read such as `cat README.md` passes. The same fact makes the gate weak for a real change: any passing command counts as evidence, not only one that shows the change worked.

## Repeated file reads in the builtin agent (SP-027)

Measured 2026-10-31 on the builtin agent (`codestral-latest`), 12 tasks on a seed of three stdlib packages (`encoding/csv`, `text/tabwriter`, `container/list`: 12 files, about 94 KB), one fresh project per task, default context config. 14 tasks ran the tool loop, the 12 plus tasks they spawned (73 `exec.turn` calls, 347,160 input chars); 8 used the `read` tool (21 reads, 9 of them repeats). The driver replaced the default agent's system prompt (it told the model to report Completed and not run `go test`), so this is not the shipped prompt.

- **A read is paid once, not on every later turn.** In 0 of 21 reads did the result appear in more than one later turn: the turn after a read is cut by `agentic_head` (26 of 73 turns), which drops the read and the exchanges before it. The model "result bytes × later turns" overcounts; it gave 69% overall and more than 100% for two tasks, which is impossible.
- **Repeated reads cost 60,597 chars: 17.5% of all `exec.turn` input** (20.9% of the 8 tasks that read). Every repeat followed a write by the same task to the same file.
- **The repeats are caused by the cut, not by verification.** The cut also drops the model's own write, so the next turn sees neither and reads the file again; one task read and rewrote `csv/reader.go` three times. A prompt saying "trust your own writes" cannot help when the write is no longer in the context.
- **At the time of this measurement, a cut read could destroy code (B-089; the whole-file `write` path was fixed in S19 PR 02).** The agentic budget inherits `gateway.truncator.max_input_chars` (12,000 chars by default), so a file over about 9,700 chars reaches the model cut short, and the `write` tool replaces the whole file with what the model saw. 5 of 12 workspaces lost code against the seed: `tabwriter.go` 18,237 → 9,900 bytes, `reader.go` 14,506 → 13,254, `writer.go` 4,962 → 729 (the body replaced with a placeholder comment), and `list.go` collapsed onto one line, so everything after the first `//` is a comment. The last two tasks were marked COMPLETED.
- `cached_tokens`: 76,288 of 222,819 `exec.turn` tokens (34.2%).
- **Recommendation: build no read cache and no "trust your writes" prompt.** The cost of a repeat is one turn of a file that the budget had already cut. What to fix first is the default budget with whole-file writes (a 12,000-char budget cannot hold one mid-sized source file) and the cut that drops the latest tool exchange. That is T-059's question, and it has data loss attached. Re-measure repeated reads after it.

Limits: one model; n=12; reads through `bash` (`cat`) are not counted; the share is in chars (tokens follow at about 0.64 tokens per char); custom system prompt; the Go toolchain is absent in the sandbox, so no task was compiled.

## Real agents through the whole daemon (SP-030)

Measured 2026-12-22 with cline 3.0.77 (`nvidia/nemotron-3.5-lightning-free`) and opencode 2.3.0 (`opencode/deepseek-v4.1-flash-free`). Each scenario ran on a real daemon with its own home and database, driven through the REST API. The seed is a small Go word counter. Agentd's own calls (planning, checks) went to a mock model.

| Scenario | cline | opencode |
| --- | --- | --- |
| One task | completed, after the B-116 fix; before it, 3 of 3 attempts failed with the work done | completed |
| Two tasks, the second depends on the first | both completed | both completed |
| Task that lacks a fact | did not ask; changed no source file and said why, but reported completed, and agentd accepted it (B-123) | asked a human; the answer could not be given as told (B-122) |
| SIGTERM during a run, then restart | no agent process left; task reset and completed | same |
| SIGKILL during a run, then restart | no agent process left; task completed; login copy left (B-125) | same |
| Two tasks at once, same workspace | both completed, both functions and tests present | same |
| Two tasks at once, two projects | both completed | both completed |

Time, over the nine completed "add a function or flag" turns read for each agent:

| Measure | cline | opencode |
| --- | --- | --- |
| Agent turn, median (range) | 46.7 s (33.1–64.4) | 19.6 s (14.0–27.5) |
| Tokens per turn, median | not reported by cline | 46,907 |

- **agentd's own wait was up to 10 s per task**, mostly 3 to 10 s. The dispatch loop polls, and backs off on every tick that starts nothing, also while tasks run (T-089). In the turns above it was at most 38% of opencode's turn.
- **From dispatch to the agent's first event took 3 to 11 s**: jail and agent start, plus the model's first reply. The two were not separated.

`make eval-agents`, all six tasks, one run each, checked on the host:

| Task | cline | opencode |
| --- | --- | --- |
| ambiguous | failed: did not ask | passed (22 s) |
| config | failed: trimmed spaces it had to keep (4 min 15 s) | passed (27 s) |
| lru | passed (2 min 7 s) | passed (22 s) |
| median | passed (50 s) | passed (23 s) |
| multi | failed: right code, no tests for it (1 min 44 s) | passed (18 s) |
| small | failed: miscounts text of only newlines (3 min 59 s) | passed (22 s) |
| Total | 2 of 6 | 6 of 6 |

**agentd marked all four failed cline runs `COMPLETED`.** Only the host's check caught them.

opencode's run was reported as failed by the test itself, on its last check: a second cline hub daemon was on the host. cline was running beside it at the time, so that is most likely the reason.

Limits: one or two runs per scenario; one model per agent, and not the same one, so the times compare these two setups and not the two agents. The two agents ran at the same time on one machine, partly beside the evaluation runs. The first opencode run used the code before the B-116 fix.
