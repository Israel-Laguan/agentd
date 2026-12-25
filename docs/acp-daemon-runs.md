# Real agents through the whole daemon (SP-030)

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

The two problems in the "lacks a fact" row, B-122 and B-123, are fixed since these runs. So is the login copy left after SIGKILL (B-125): the next `agentd start` with the same `$TMPDIR` removes it. One left by an older agentd has no lock file and must be removed by hand.

Limits: one or two runs per scenario; one model per agent, and not the same one, so the times compare these two setups and not the two agents. The two agents ran at the same time on one machine, partly beside the evaluation runs. The first opencode run used the code before the B-116 fix.
