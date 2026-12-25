# Reviewing pull requests

Playbook for reviewers checking a PR branch before approving. Authors should follow [`CONTRIBUTING.md`](CONTRIBUTING.md); autonomous agents follow [`GUARDRAILS.md`](GUARDRAILS.md).

## Prerequisites

- Go 1.26+
- GNU Make
- [`golangci-lint`](https://golangci-lint.run/) at `$(go env GOPATH)/bin/golangci-lint` (same path the Makefile uses)
- Node.js 22.12+ with npm — required to run `make lint-md` (markdownlint-cli2). Run `npm ci` at the repo root once (`lint:md` drives the checker).
- [`lychee`](https://github.com/lycheeverse/lychee) link-checker binary — required for `make lint-links` (single binary; install per its README).
- For PRs that touch `web/`: additionally `npm ci` in `web/`.

> `make check` (the required merge gate) runs `lint-docs` = `lint-md` + `lint-links`, so the
> Node and lychee prerequisites above are mandatory for a clean gate, not just `web/` PRs.

## Checkout the PR branch

```sh
git fetch origin
git checkout <pr-branch>
```

## Verification order

Run these on the PR branch. Order is fastest-fail first; `make check` is the required merge gate.

| Step | Command | What it proves |
| --- | --- | --- |
| Deps | `make tidy` | `go.mod` / `go.sum` are consistent |
| Compile | `make build` | `cmd/agentd` builds to `bin/agentd` |
| LOC | `make loc` | File size limits ([`tools/checkloc`](tools/checkloc): 300 default, 500 for `*_test.go`, 400 under `docs/`) |
| Lint | `make lint` | `golangci-lint` + [`depguard`](.golangci.yml) architecture rules |
| Tests (while iterating) | `make test PKG=./path/... RUN=TestName` | Race-enabled tests for one package or test |
| Tests (full) | `make test` | Race-enabled tests for `./...` |
| Full gate | `make check` | `loc` + `minfunc` + `lint` + `test` + `lint-docs` (required before merge) |
| Feature tests (if API/queue touched) | `make test PKG=./internal/api/tests/feature` | API feature tests under `./internal/api/tests/feature/` |
| Web (if `web/` changed) | `cd web && npm run build && npm run lint` | Next.js build + ESLint |

### Targeted checks (while iterating or large PRs)

```sh
make test PKG=./internal/queue/worker/...
make test PKG=./internal/api/controllers/... RUN=TestGateway
```

Use scoped `PKG` / `RUN` while editing; run `make test` (all packages) or `make check` before merge. See [`CONTRIBUTING.md`](CONTRIBUTING.md#testing).

## Go toolchain troubleshooting

`make build`, `make lint`, `make test`, `make coverage`, and `make test PKG=./internal/api/...` use:

- `GOCACHE=$(pwd)/.gocache` — avoids stale **build** artefacts after `git checkout` or branch switches
- `GOMODCACHE` from your environment, otherwise `$(HOME)/go/pkg/mod` — avoids empty module caches in some IDE/agent environments

Because Make uses `GOMODCACHE ?= ...`, an inherited sandbox value can still win. In agent/sandbox shells, set `GOMODCACHE="$HOME/go/pkg/mod"` before running Make.

**Prefer Makefile targets** over bare `go test`, but pin cache env first in constrained shells.

### Symptoms

- `no required module provides package …` while `go.mod` looks correct (often wrong/empty `GOMODCACHE`)
- `make lint` or `golangci-lint` fails locally but passes elsewhere (or on a fresh clone)
- Phantom compile or type-check errors that disappear after a clean build
- Inconsistent results between `make test` and a bare `go test`

### Fixes (try in order)

1. **Pin cache env, then use Makefile targets**:

   ```sh
   export GOMODCACHE="$HOME/go/pkg/mod"
   export GOCACHE="$(pwd)/.gocache"
   make build && make lint && make test
   ```

   (`make check` is fine too once this env is set.)
2. **Reset workspace build cache** — `rm -rf .gocache` then `make check`.
3. **Refresh modules** — `go mod download` (or `make tidy`), then retry.
4. **Manual override** (if you must run tools outside Make):

   ```sh
   env GOCACHE=$(pwd)/.gocache GOMODCACHE="$HOME/go/pkg/mod" go test -race ./path/...
   env GOCACHE=$(pwd)/.gocache GOMODCACHE="$HOME/go/pkg/mod" golangci-lint run ./...
   ```

5. **Last resort** — `go clean -cache` clears the **global** build cache and affects all Go projects on your machine.

`.gocache/` is listed in [`.gitignore`](.gitignore) and is safe to delete anytime.

## Code review checklist

Mechanical checks above are necessary but not sufficient. Also verify:

- **Architecture / layers** — [`docs/architecture.md`](docs/architecture.md), [`docs/guardrails.md`](docs/guardrails.md); `internal/models` must not import outward packages (`depguard`).
- **Size and complexity** — [`GUARDRAILS.md`](GUARDRAILS.md) Signs #2–#3: file/function limits; no new blanket `//nolint` for `funlen`, `cyclop`, `depguard`, or `revive`.
- **Style** — [`STYLEGUIDE.md`](STYLEGUIDE.md).
- **Tests** — Behavior changes include tests; BDD flows use `*.feature` plus `*_feature_steps_test.go`.
- **PR scope** — One concern per PR; description explains *why*, not only *what*.

## What “green” means

- `make check` exits 0 with no warnings on the PR branch.
- If `web/` changed: `npm run build` and `npm run lint` pass in `web/`.
- You have read the diff for the invariants above, not only run the commands.
