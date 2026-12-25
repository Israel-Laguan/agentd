# Contributing to agentd

## Getting Started

### Prerequisites

- Go 1.26+
- GNU Make
- SQLite (for development; the project uses `modernc.org/sqlite` which bundles a pure-Go driver)
- Node.js 22.12+ with npm (for markdown linting)
- [lychee](https://github.com/lycheeverse/lychee) link-checker binary (for link validation)

### Setup

```sh
git clone <repo-url>
cd agentd
make tidy        # download dependencies
make check       # run full quality gate (loc + minfunc + lint + test + lint-docs + check-commits)
make hooks-install  # optional: pre-push hook running make check-commits (hooks are per-clone)
```

## Development Workflow

1. Create a feature branch: `git checkout -b feat/your-feature` or `fix/your-fix`.
2. Make your changes. Write tests alongside behavior changes.
3. Run `make check` locally before pushing.
4. Open a PR with a clear description of the change and any architectural decisions.

### PR size limit

Each PR must change fewer than 100 files and at most 2000 *source* lines
(additions plus deletions among files that are actually reviewed). Generated
files and machine-produced churn (lockfiles, minified assets, build caches)
are excluded from the accounting, because their churn is one-for-many noise —
not code a maintainer will read.

The `CI (PR size)` workflow (`.github/workflows/ci-pr-size.yml`, gate in
`tools/ci/pr_size.sh`) fails the PR otherwise. A maintainer can waive it for
one PR by adding the `large-pr-ok` label (adding or removing the label
re-runs the check); use it only for changes that cannot be split, such as
generated or mechanical moves.

### Commit trailers

Commits must not carry a `Co-Authored-By` trailer. `make check-commits` (part of `make check`, and a CI step on PRs) rejects one on any commit the branch adds over `origin/main`; commits already on main are exempt. CI also rejects the trailer in the PR title or body, because a squash merge copies both into main.

## Make Targets

All compile/lint/test targets use `GOCACHE=$(pwd)/.gocache` and `GOMODCACHE` from your environment (defaulting to `$(HOME)/go/pkg/mod`). In agent/sandbox shells, export `GOMODCACHE="$HOME/go/pkg/mod"` before running `make` so inherited empty caches do not break module resolution. See [`REVIEW.md`](REVIEW.md#go-toolchain-troubleshooting) if tests fail with missing modules or stale builds.

| Target | Description |
| --- | --- |
| `make build` | Compile the binary to `bin/agentd` |
| `make test` | Race-enabled tests (default: all packages `./...`) |
| `make test PKG=./internal/api/...` | Same, scoped to one package tree |
| `make test PKG=./path/... RUN=TestFoo` | Same, one package and test name regex |
| `make test PKG=./internal/api/tests/feature` | API feature tests (formerly e2e) |
| `make test-e2e` | Journey suite against a live podman stack (`test/e2e`, about 5 min of tests plus image builds); also run by CI weekly and on changes to `test/e2e/`, `devenv/`, the `Makefile`, `Dockerfile`, `.dockerignore` or `ci-e2e.yml` (not Markdown-only) |
| `make test-ui` | Playwright UI tier against a live default-profile stack (`web/e2e`, real browser, real daemon); also run by CI weekly and on changes to `web/`, `devenv/`, `internal/api/`, `internal/config/`, the Go wire types listed in `ci-e2e-ui.yml`, the `Makefile`, `Dockerfile`, `.dockerignore` or the workflow (not Markdown-only or `*_test.go` changes) |
| `make coverage` | Run tests with coverage report |
| `make lint` | Run `golangci-lint` (includes `depguard`, `cyclop`, `funlen`, `revive`) |
| `make loc` | Check tracked file line counts: 300 default, 500 for `*_test.go`, 400 under `docs/` (see [`docs/guardrails.md`](docs/guardrails.md) / [`GUARDRAILS.md`](GUARDRAILS.md)) |
| `make check-commits` | Fail if a commit added over `origin/main` (`BASE=` to override) has a `Co-Authored-By` trailer; commits already on main are exempt |
| `make hooks-install` | Write an opt-in `.git/hooks/pre-push` that runs `make check-commits` (per clone) |
| `make check` | `loc` + `minfunc` + `lint` + `test` + `lint-docs` + `check-commits` (full quality gate) |
| `make tidy` | Run `go mod tidy` |

## Code Standards

- Read [`docs/guardrails.md`](docs/guardrails.md) for size limits, layer boundaries, and the pre-commit checklist.
- Read [`STYLEGUIDE.md`](STYLEGUIDE.md) for coding conventions and style expectations.
- Read [`docs/architecture.md`](docs/architecture.md) for system invariants and data flows.

### Provider intake — no new native adapters

**No new native provider adapters.** New providers are added as LiteLLM model
aliases or openai-compatible `gateway.providers` entries. The native
provider adapters (`anthropic`, `ollama`, `horde`) are in **maintenance mode**
(bug-fix only) and must not gain new features. The `adapter: openai` wire format
is the single hardened path and underpins the two-topology connector model: a
**direct path** for a single endpoint, and a **managed proxy path** (LiteLLM /
Portkey / OpenRouter) for provider diversity. See
[`docs/llm-connector-strategy.md`](docs/llm-connector-strategy.md).

## Testing

- Unit tests: `*_test.go` files alongside the code they test. Use table-driven tests for multi-case scenarios.
- BDD tests: `*.feature` files with Godog step definitions in `*_feature_steps_test.go` files.
- All tests must pass with the race detector enabled (CI runs `make test`, which uses `-race`).
- On a PR, `CI (Go)` restores the Go test cache saved by the last `main` run, so `go test` re-runs only the packages your diff reaches; the rest log `(cached)`. To test every package cold, add the `full-ci` label: that starts a new run (re-running an old run keeps its original labels, so it still restores the cache). A PR that changes only documentation (`docs/**`, `*.md`, `.markdownlint.json`, `.lychee.toml`) skips lint and tests; the commit, LOC and docs checks still run.

**While editing** — run only what you changed:

```sh
make test PKG=./internal/api/controllers/... RUN=TestGateway
```

**Before push** — full gate:

```sh
make check
```

Avoid bare `go test` unless you set the same env as Make (`GOCACHE` and `GOMODCACHE="$HOME/go/pkg/mod"`; see [`REVIEW.md`](REVIEW.md#go-toolchain-troubleshooting)).

## Pull Request Guidelines

- Keep PRs focused. One concern per PR.
- Describe the "why" in the PR body, not just the "what."
- Reference any relevant architectural invariants or guardrails affected by the change.
- Ensure `make check` passes on the PR branch.
- Reviewers: see [`REVIEW.md`](REVIEW.md) for the verification checklist (build, lint, tests, cache troubleshooting).
