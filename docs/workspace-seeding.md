# Workspace Seeding Guide

This document describes how to reliably populate a project workspace **before**
any worker claims and executes tasks. Three complementary mechanisms are
provided to eliminate the race between workspace seeding and task dispatch.

---

## Problem

`POST /api/v1/projects/materialize` creates an empty workspace at
`~/.agentd/projects/<project-id>/`. Without explicit seeding, workers may
dispatch against an empty directory, causing task failures or sandbox
violations.

---

## Explicit empty-workspace start

Chat-created plans intentionally opt in to an empty execution environment by
sending `start_empty_workspace: true` during approval. The daemon creates the
workspace and transitions dependency-free root tasks to `READY`; dependent
tasks remain `PENDING` until their dependencies complete. This is an explicit
execution-environment choice, not evidence that the host or container has a
populated source tree.

The compose `mockllm` and the operator-provided internal LiteLLM are separate
model backends. The browser and the API-level QA runner must use the
operator-provided backend for real execution results.

## Recommended Workflow: Option A — `source_path` on Materialize

The simplest and safest approach. Include a `source_path` field pointing to a
local directory whose contents will be **atomically copied** into the workspace
before any tasks become claimable:

```bash
curl -X POST http://127.0.0.1:8765/api/v1/projects/materialize \
  -H 'Content-Type: application/json' \
  -d '{
    "project_name": "my-project",
    "source_path": "/path/to/local/repo",
    "tasks": [
      {"temp_id": "t1", "title": "Build", "description": "Run make build", "assignee": "SYSTEM"}
    ]
  }'
```

**Behavior:**

- The server copies `source_path` into a staging directory under the projects
  root first, then creates the project and its workspace directory and swaps the
  finished copy in. A copy that fails partway (an unreadable file, a full disk)
  fails the request with no project, no tasks and no directory left behind.
- `source_path` must resolve, after following symlinks, under `api.source_root`
  (default: your home directory) and must not overlap the agentd home. Anything
  else returns `400`; see [`config-reference.md`](config-reference.md#api).
- All files from `source_path` are recursively copied (symlinks are skipped).
- Only after the copy completes are tasks transitioned from `PENDING` to `READY`.
- Workers cannot claim the tasks until the copy finishes.

**Guarantees:**

- Tasks are `READY` in the response — workspace is already populated.
- No race window: copy is synchronous within the HTTP request.

---

## Option B — Explicit `workspace/ready` Endpoint

When `source_path` is **not** provided, tasks are created in `PENDING` state.
Workers will **not** claim `PENDING` tasks. After seeding the workspace
externally (e.g., via rsync, git clone, file copy), signal readiness:

```bash
# 1. Materialize (tasks start PENDING)
RESP=$(curl -s -X POST http://127.0.0.1:8765/api/v1/projects/materialize \
  -H 'Content-Type: application/json' \
  -d '{"project_name":"my-project","tasks":[...]}')
PROJECT_ID=$(echo "$RESP" | jq -r '.data.project.ID')

# 2. Seed workspace externally
rsync -a ./my-repo/ ~/.agentd/projects/$PROJECT_ID/

# 3. Signal workspace is ready — unlocks tasks to READY
curl -X POST http://127.0.0.1:8765/api/v1/projects/$PROJECT_ID/workspace/ready
```

**Behavior:**

- `POST /api/v1/projects/{id}/workspace/ready` checks that the workspace
  directory is non-empty.
- If empty, returns `409 Conflict` with error message. A project created with
  `start_empty_workspace` and no `source_path` is the exception: its directory
  is created if needed and its tasks are unlocked. Use this if creating the
  workspace failed.
- If populated, transitions all `PENDING` tasks to `READY`.

---

## Option C — Worker-Level Safety Net

As an additional safety measure, the worker emits a `WARNING` event if it
encounters an empty workspace directory at dispatch time. This helps detect
misconfigured pipelines where neither Option A nor Option B was used.

The warning event has type `WARNING` and payload:

```text
workspace empty at dispatch time; consider using source_path on materialize or calling POST /workspace/ready after seeding
```

This warning does **not** block execution — it serves as an observable signal
for monitoring.

---

## Task State Machine

```text
       source_path set          start_empty_workspace=true       neither option
            │                             │                              │
            ▼                             ▼                              ▼
      PENDING (brief)                  PENDING (brief)                    PENDING
            │                             │                              │
      copy completes                 workspace created                  seed externally
            │                             │                              │
            └──────────────┬──────────────┘                              │
                           ▼                                             ▼
                         READY                                    workspace/ready call
                                                                         │
                                                                         ▼
                                                                       READY
```

---

## API Reference

### POST /api/v1/projects/materialize

Extended request body:

| Field          | Type     | Required | Description |
|----------------|----------|----------|-------------|
| `project_name` | string   | yes      | Project display name |
| `description`  | string   | no       | Project description |
| `source_path`  | string   | no       | Local directory to copy into workspace before tasks become claimable |
| `start_empty_workspace` | boolean | no | Explicitly start with an empty workspace; root tasks become `READY` when true |
| `tasks`        | array    | yes      | Array of task drafts |

### POST /api/v1/projects/{id}/workspace/ready

Signals that workspace content has been seeded externally. Transitions all
`PENDING` tasks for the project to `READY`.

**Responses:**

- `200 OK` — Tasks unlocked. Body: `{"data": {"tasks": [...]}}`
- `409 Conflict` — Workspace directory is empty. Not returned for a project created with `start_empty_workspace` and no `source_path`.

---

## Best Practices

1. **Prefer `source_path`** for deterministic, race-free seeding.
2. Use the `workspace/ready` endpoint for large repos where rsync/git-clone
   takes significant time and you want progress visibility.
3. Monitor for `WARNING` events to detect pipelines that bypass both options.
4. Always use **relative paths** in task descriptions to avoid sandbox
   violations — the LLM's working directory is the workspace root.
