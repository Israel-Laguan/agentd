# B-124: cline searches the web without asking, past the egress list

| Field | Value |
| --- | --- |
| Type | bug |
| Status | done |
| Priority | P1 |
| Sprint | backlog (found by SP-030, S23) |
| Severity | major |
| Links | `internal/agent/acp/adapters/cline.yaml`, `internal/agent/acp/permission.go`, `docs/acp-presets.md`, US-011 (quirk table) |

## Symptoms

A jailed cline run gets live results from the internet. agentd neither allows nor refuses it.

## Repro

1. Run an underspecified task on cline 3.0.77 with ClinePass.
2. In the timeline, look for `web_search` calls and their permission rows.

## Expected

A tool that reaches the internet goes through agentd's checks, or is off.

## Actual

In one task: 8 `web_search` calls, 0 permission requests, all with results. Every `read_files`, `search_codebase` and `run_commands` call in that task asked first (7 of 7). In the whole database, with `editor`, it was 108 of 108.

## Notes

- The egress list allows only cline's two hosts, so the search goes through one of them, probably `api.cline.bot` (inferred, not observed). The jail cannot tell it from a model call.
- Making cline ask is not enough: it reports the search as kind `search`, which agentd checks as a file read (`toolForKind`) and would allow.
- Risks: project text can leave in a query, and page text can carry instructions into a run that edits files.
- `docs/acp-presets.md` and `cline.yaml` said cline "asks before every tool". Corrected with this ticket.
- Not checked: whether cline has a setting that turns it off, and whether opencode has the same kind of tool. opencode used none in these runs.
- cline's `fetch` did ask, in an evaluation run, and agentd refused it.

## Resolution

Done on `feat/s24-pr03`. The preset writes `{"tools": {"web_search": {"enabled": false}}}` to `~/.cline/data/settings/global-settings.json` in the run's home. cline turns the search on when that setting is missing.

- **Why it never asked:** the search is a "model tool". The provider runs it inside the model call, and cline's own types say it has "no local executor or approval lifecycle". So no permission check in agentd can catch it.
- **Checked** on the real cline 3.0.77 in ACP mode, with no network and a fake model endpoint. Without the setting, the request offers the model `web_search`. With it, the request does not, and `search_codebase` is still there. Not checked in a full run with a real model.
- **`toolForKind` is unchanged:** cline's `search_codebase` has the same kind, `search`, and asks. Refusing the kind would stop local code search.
- **Left open:** the setting is a file in the run's home, which the agent's shell can write. A command that does so still passes agentd's checks for `bash`. opencode was not checked for a tool of this sort.
