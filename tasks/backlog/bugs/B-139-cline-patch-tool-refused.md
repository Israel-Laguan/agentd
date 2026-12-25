# B-139: cline with a GPT or Codex model cannot edit files

| Field | Value |
| --- | --- |
| Type | bug |
| Status | done |
| Priority | P2 |
| Sprint | backlog (found by the review of S24 PR 03) |
| Severity | major |
| Links | `internal/agent/acp/tool_args.go`, `internal/agent/acp/client_calls.go`, `docs/acp-presets.md` |

## Symptoms

agentd refuses every edit cline makes with a GPT or Codex model. Such a run can change files only through shell commands.

## Actual

For these models cline 3.0.77 offers `apply_patch` in place of `editor`, and asks with kind `other`. agentd refuses that kind: `tool kind "other" is not one agentd can check`.

## Resolution

Done on `feat/s24-pr03`. The owner chose to check the call, not to keep refusing it.

- A call of kind `other` titled `apply_patch` is an edit. The hooks check one write for each file named by an Add, Update, Delete or Move line, with the whole patch as its content.
- A patch that names no file, or has a header with no path, is refused. So is any patch in a read-only session.
- A completed patch counts as work, and its files are in the note to the next attempt.
- **Checked** on the real cline 3.0.77 under agentd's driver, with a scripted model named `openai/gpt-oss-120b` and no network: a patch that adds, changes and moves files was applied, and one for a missing file was recorded as failed. Not checked with a real GPT model.

**Left open:** with `write` behind the approval gate, a patch of several files cannot finish. Each file needs its own approval, and a resumed turn has only one. The gate also matches an approval by tool name, not by the call the human saw. That is older than this ticket and true of every write.
