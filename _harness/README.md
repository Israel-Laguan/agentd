# `_harness/`

This directory holds the builtin agentic harness extracted from `agentd` at commit `9cd67e9b` (the last `main` commit before T-071 part 2).

- **What it is:** The builtin agent loop, worker host/tiered execution pipeline, context/filecontext/subagent/runtime/tools/session/capabilities packages, harness docs, and unported builtin e2e journeys, written to be driven in-process by `agentd`'s worker.
- **Status:** Parked and unmaintained. It does not build on its own, and `agentd` no longer runs or compiles it.
- **Tooling:** Because the directory name starts with `_`, Go tooling (`go list`, `go build`, `go test`, `go vet`, `golangci-lint`) ignores it. `tools/checkloc` and `tools/checkminfunc` also exclude `_harness/**`.
- **Tracking:** Tasks, bugs, and improvements for the builtin harness are not tracked in `agentd`. Historical harness backlog items live in `_harness/backlog/`.
