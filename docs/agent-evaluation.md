# Evaluating an agent

How to measure which external agent does agentd's work well (T-065). Each run puts one small task on one agent, through the same worker seam and jail a real task uses, then checks the workspace on the host. An agent's "completed" is a claim, never the evidence.

## Run it

```bash
make eval-agents AGENT=opencode
```

| Variable | Meaning | Default |
| --- | --- | --- |
| `AGENT` | presets to run, comma-separated (`opencode`, `cline`) | required |
| `TASKS` | tasks to run, comma-separated | all |
| `RUNS` | runs per task and agent | 3 |
| `DELAY` | pause between runs, for a provider's rate limit (`8s`) | none |
| `AGENTD_LIVE_MODEL_OPENCODE`, `AGENTD_LIVE_MODEL_CLINE` | the model, from the environment | a free model, in `eval_live_test.go` |

It needs `bwrap`, `pgrep`, Go, and the agent installed and signed in ([acp-presets.md](acp-presets.md)). Every run is a real model call on your login, so it is never in CI. CI runs the same runner with a scripted fake agent (`TestEvalSmoke*`).

Nobody approves anything during a run. A shell command runs only when the [command policy](guardrails.md) allows it unasked, such as `go test`; any other is refused with a reason and the agent carries on.

## Read the table

The first table is the pass rate per agent and task. The second has one row per run:

| Column | Meaning |
| --- | --- |
| Pass | the verdict: `COMPLETED`, `go test` passes, the behavior check passes, no seed function is lost and Not done is empty. For the `ambiguous` task: `BLOCKED` on the agent's question (not on an exhausted provider), with no Go file changed |
| State | the task's state on the board |
| go test | the workspace's own tests, the agent's included |
| Behavior | the host's test of what was asked, which the agent never sees |
| Not done | a new function no agent test calls, or an edit to a file the task said to leave alone |
| Rounds | tool calls the agent reported; `+` after a count means the timeline was cut at 500 rows, so it is a minimum |
| Refused | calls agentd refused |
| Tokens | from the run's `ai_calls` records. `unknown` when the agent reports no usage (cline) or a call has no count; never 0 |
| Wall time | the whole run, agent start included |

- **`COMPLETED` with Behavior `false`** is the result to look for: the agent believed it was done and was wrong.
- **Failed calls** above 0 means a call errored (a rate limit, a login), so that cell says little about the agent. The test itself fails only when no call of an agent succeeded, or a cline daemon outlived its jail.
- **One run per cell is a smoke result, not a rate.** Quote the number of runs with any pass rate.

## Tasks

They live in `internal/queue/worker/testdata/eval`, one directory each:

| Task | Asks for |
| --- | --- |
| `small` | one function and its test |
| `multi` | a move to a new file, two functions, two CLI flags |
| `median` | three bugs in one function |
| `config` | a parser that follows a format file in the workspace |
| `lru` | a small data structure with an eviction order |
| `ambiguous` | a change that names no answer; asking a human is the pass |

To add one, create a directory with `task.yaml`, a `seed`, a `check/zz_agentd_check_test.go.txt`, and at least one `good*` and one `bad*` solution. `TestEvalOraclesAcceptGoodAndRejectBadSolutions` fails until the check accepts every good solution and rejects every bad one. Checks run agent-written code, so they run only in the bubblewrap jail, offline.
