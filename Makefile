GO ?= go
GOLANGCI_LINT ?= $(shell $(GO) env GOPATH)/bin/golangci-lint
# Comma-separated patterns for merged coverage (default: entire module). Override to narrow the denominator, e.g. internal-only: $(shell go list ./internal/... | paste -sd, -)
COVERPKG ?= ./...

.PHONY: print-pkg build test test-integration test-fakeacp test-e2e eval-agents test-ui test-bins coverage run tidy lint lint-install loc minfunc minfunc-accept check check-commits hooks-install podman-test lint-md lint-links lint-docs smoke-contract dev-build dev-up dev-up-all dev-up-ui dev-down dev-clean dev-logs

# Workspace-local GOCACHE; default GOMODCACHE to the user module cache (agent
# sandboxes often set an empty GOMODCACHE and break go test / make build).
GOMODCACHE ?= $(HOME)/go/pkg/mod
# Workspace-local GOCACHE for all compile/lint/test paths to avoid stale-build
# artefacts when switching branches or when the global cache becomes inconsistent.
GO_ENV = env GOCACHE=$(CURDIR)/.gocache GOMODCACHE=$(GOMODCACHE) GOTOOLCHAIN=go1.26.12+auto

build:
	$(GO_ENV) $(GO) build -o bin/agentd ./cmd/agentd

# Scoped runs: make test PKG=./internal/api/controllers/... RUN=TestGateway
# Default: agentd's own packages only. The roots are listed, not ./..., so
# go list never walks web/node_modules (npm packages can ship Go code, B-075).
# $(shell) drops go list's exit status, so a failure yields ./GO_LIST_FAILED,
# which every go command then refuses, instead of a silently short list.
PKG ?= $(shell go list -f '.{{slice .ImportPath (len .Module.Path)}}' ./agentkit/... ./cmd/... ./internal/... ./tools/... || echo ./GO_LIST_FAILED)
# Prints the default package list, one per line; tools/ci/makefile_pkg_test.go pins it.
print-pkg:
	@printf '%s\n' $(PKG)

RUN ?=
TEST_FLAGS = -v -race -cover
ifneq ($(strip $(RUN)),)
TEST_FLAGS += -run $(RUN)
endif

# A scoped run (PKG set by the caller, or RUN set) skips the fixed
# integration suite below; plain make test and make check keep it.
TEST_DEPS := test-integration test-fakeacp
ifneq ($(origin PKG),file)
TEST_DEPS :=
endif
ifneq ($(strip $(RUN)),)
TEST_DEPS :=
endif

test: $(TEST_DEPS)
	$(GO_ENV) $(GO) test $(TEST_FLAGS) $(PKG)

# The memory curator tests import internal/memory, which the queue-test-isolation
# depguard rule forbids in untagged queue tests, so they carry
# //go:build integration. Run them here so make test, make check and CI cover them.
test-integration:
	$(GO_ENV) $(GO) test -race -tags integration ./internal/queue -run 'CurateMemories|CuratorDelay|MemoryRecallProvider'

# The devenv image builds agentd with -tags fakeacp (Dockerfile dev stage, T-069).
# Test the tagged files here so make test, make check and CI compile and cover them.
test-fakeacp:
	$(GO_ENV) $(GO) test -race -tags fakeacp ./internal/agent/acp ./cmd/agentd -run '^TestFake.*|^TestProduction.*'

# E2E tests against live devenv stack. Starts devenv if not already running
# (or reuses it). dev-up brings up every active profile, not just `default`,
# because J09-A/J10/J23/J24 run against the faults, disk, scheduler and acp
# profiles (J07, J09-B, J12 and J16 were removed with the harness repository).
# Runs with -tags=e2e and does not run with `make test`.
#
# The full suite is slow: J08 alone waits out a ~2m recovery window, and J10
# holds for several watchdog passes to prove dedup.
#
# -count=1 disables Go's test result cache, which silently masks reruns (e.g.,
# run 2 with `-count=1 removed` would report "ok (cached)" in 0s, hiding a
# real second invocation). This is mandatory when running the suite repeatedly
# to verify flakiness fixes.
test-e2e: dev-up
	$(GO_ENV) $(GO) test -v -race -tags=e2e -count=1 -timeout=1800s ./test/e2e/...

# eval-agents runs the evaluation tasks (T-065) on real agents and prints a
# results table: make eval-agents AGENT=opencode [TASKS=small,multi] [RUNS=3]
# [DELAY=8s]. It uses your agent login and makes real model calls, so it is
# never in CI. How to read the table: docs/agent-evaluation.md.
eval-agents:
	@test -n "$(AGENT)" || { echo "usage: make eval-agents AGENT=opencode[,cline] [TASKS=small,multi] [RUNS=3] [DELAY=8s]" >&2; exit 2; }
	AGENTD_LIVE_ACP="$(AGENT)" AGENTD_LIVE_TASKS="$(TASKS)" AGENTD_LIVE_RUNS="$(RUNS)" AGENTD_LIVE_DELAY="$(DELAY)" \
		$(GO_ENV) $(GO) test -v -tags=live -count=1 -timeout=12h -run '^TestLiveAgentEvaluation$$' ./internal/queue/worker/

# UI smoke (web/e2e, Playwright) against the default-profile stack. Unlike
# test-e2e this needs no Go, and it starts only the profiles the board and
# its API need. One-time browser install per clone:
#   cd web && npx playwright install chromium
# dev-up-ui returns once every container is healthy, web included (its
# compose healthcheck answers on :3000 and warms the Next.js dev compile).
test-ui: dev-up-ui
	# The web container keeps its own node_modules (B-103), so the host needs its own.
	@test -x web/node_modules/.bin/playwright || (cd web && npm ci)
	cd web && npx playwright test

# Compile (but don't run) per-package test binaries, e.g. for a debugger that
# needs a standalone `go test -c` binary. Output is scoped to bin/test/ (git-
# ignored) instead of littering the repo root.
TESTBIN_DIR := bin/test

test-bins:
	@mkdir -p $(TESTBIN_DIR)
	@for pkg in $(PKG); do \
		name=$$(echo $$pkg | sed 's#^\./##; s#/#_#g'); \
		echo "compiling $$pkg -> $(TESTBIN_DIR)/$$name.test"; \
		$(GO_ENV) $(GO) test -c -o $(TESTBIN_DIR)/$$name.test $$pkg || exit 1; \
	done

smoke-contract:
	$(GO_ENV) $(GO) test -count=1 ./internal/gateway/providers -run 'WireContract|TestWireContract_ErrorStatusMapping|TestOpenAIWireContract'
	@echo "Runtime smoke: tools/diag/llm-smoke.sh <base_url> <model> [key]"

coverage:
	$(GO_ENV) $(GO) test -v -race -covermode=atomic -coverpkg=$(COVERPKG) -coverprofile=coverage.out $(PKG)
	$(GO) tool cover -html=coverage.out

run:
	$(GO) run ./cmd/agentd

tidy:
	$(GO) mod tidy

lint:
	$(GO_ENV) $(GOLANGCI_LINT) run $(PKG)

lint-install:
	$(GO) install -v github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.12.2

podman-test:
	podman build -f test/container/Dockerfile -t agentd-test .
	podman run --rm agentd-test

# Compose file paths must be absolute: podman-compose 1.3.0 chdirs before
# re-opening the file, so a relative -f fails depending on how it is invoked.
COMPOSE := $(CURDIR)/devenv/compose.yaml

# Every profile must be named in one invocation. podman-compose 1.3.0
# resolves depends_on only within the *activated* profiles, so bringing up a
# single non-default profile alone fails with KeyError: 'litellm'.
COMPOSE_PROFILES := --profile default --profile faults \
                     --profile disk \
                     --profile scheduler --profile acp

# The UI smoke (web/e2e) needs the default profile plus web: agentd + litellm +
# mockllm + web. Nothing in the UI tier touches the other variants, and
# leaving them down is what keeps `make test-ui` (and the CI UI job) cheap.
# web has its own profile (T-077): the journey suite never calls it, so a
# failing web build (B-093) must not fail `make dev-up` / `make test-e2e`.
COMPOSE_PROFILES_UI := --profile default --profile web

# Everything, board included: `make dev-up-all`, and the set that down, clean
# and logs must name so a running web container is stopped with the rest.
COMPOSE_PROFILES_ALL := $(COMPOSE_PROFILES) --profile web

# dev-up blocks until every container with a healthcheck is healthy. podman-compose
# does not reliably honour depends_on service_healthy, and `up -d` returns as soon
# as containers exist; without this wait the first tasks reach litellm while it is
# still refusing connections, which trips the circuit breaker for its full timeout.
DEV_HEALTH_WAIT ?= 180

# All the agentd services share one prebuilt image (B-007). podman-compose tags a
# separate image per service when each declares its own build:, which meant one Go
# compile per agentd service on every dev-up. Building the tag once here leaves
# compose with nothing to build for them, so a dev-up compiles exactly once.
# --build is kept for mockllm, which still has its own build context.
# Exported so devenv/compose.yaml resolves ${AGENTD_IMAGE:-agentd:local} to the
# same tag that dev-build just produced. Keep the two in sync.
export AGENTD_IMAGE ?= agentd:local

dev-build:
	podman build --target dev -t $(AGENTD_IMAGE) .

# The agentd containers must be recreated to pick up the freshly built
# agentd:local: podman-compose compares the service image by tag, so a plain
# `up` leaves the previous container (and binary) running -- verified, the
# running container keeps the old image ID across a rebuild.
#
# Recreation is scoped to the agentd containers, removed by hand and then
# recreated by the `up` below. `--force-recreate` is deliberately not used: it
# applies to every service in every activated profile, and web's command is
# `npm ci && npm run dev` on the bind-mounted host tree, so it would delete and
# reinstall web/node_modules and kill the developer's live dev server on every
# dev-up -- including every e2e run, since test-e2e depends on dev-up. It also
# tore down and raced the recreated litellm/mockllm dependencies.
#
# The name filter matches only the agentd variants (agentd_agentd_1,
# agentd_agentd-healing_1, ...); litellm, mockllm and web do not match. This
# requires web to have no depends_on: agentd -- see devenv/compose.yaml.
#
# The dev-up body, shared by the full stack and the default-only UI stack;
# PROFILE_ARGS is set per target below. One definition so the recreate and
# health-wait cannot drift between the two targets.
define dev-up-recipe
	@for id in $$(podman ps -aq --filter label=io.podman.compose.project \
	    --filter name=agentd_agentd); do podman rm -f $$id; done
	podman compose -f $(COMPOSE) $(PROFILE_ARGS) up --build -d
	@echo "waiting up to $(DEV_HEALTH_WAIT)s for containers to become healthy"
	@deadline=$$(( $$(date +%s) + $(DEV_HEALTH_WAIT) )); \
	while :; do \
		pending=$$(podman ps --filter label=io.podman.compose.project --format '{{.Names}} {{.Status}}' $(if $(findstring --profile web,$(PROFILE_ARGS)),,| grep -v '^agentd_web_') | grep -E 'starting|unhealthy' || true); \
		[ -z "$$pending" ] && break; \
		if [ $$(date +%s) -ge $$deadline ]; then echo "not healthy in time:"; echo "$$pending"; exit 1; fi; \
		sleep 2; \
	done
endef

dev-up: PROFILE_ARGS := $(COMPOSE_PROFILES)
dev-up: dev-build
	$(call dev-up-recipe)

# Every variant plus the web app, for a human who wants the board in a browser.
dev-up-all: PROFILE_ARGS := $(COMPOSE_PROFILES_ALL)
dev-up-all: dev-build
	$(call dev-up-recipe)

# Default profile and web, for the Playwright tier: `make test-ui` and the CI
# UI workflow bring up the stack through this target.
dev-up-ui: PROFILE_ARGS := $(COMPOSE_PROFILES_UI)
dev-up-ui: dev-build
	$(call dev-up-recipe)

dev-down:
	podman compose -f $(COMPOSE) $(COMPOSE_PROFILES_ALL) down

# dev-clean is like dev-down but also removes all named volumes, forcing a
# clean database and cache on the next dev-up. Use this for repeated test
# runs that need to verify fixes; plain dev-down keeps volumes intact so
# state persists across restarts (useful for manual testing).
dev-clean:
	podman compose -f $(COMPOSE) $(COMPOSE_PROFILES_ALL) down -v

dev-logs:
	podman compose -f $(COMPOSE) $(COMPOSE_PROFILES_ALL) logs -f

loc:
	$(GO) run ./tools/checkloc --max-lines 300

minfunc:
	$(GO) run ./tools/checkminfunc --min-lines 3

# Accept current set of short functions into the baseline (use when a short
# function is intentional, e.g. interface method or trivial helper).
minfunc-accept:
	$(GO) run ./tools/checkminfunc --min-lines 3 --update-baseline

# Docs linting. Dependencies: `npm install` (markdownlint-cli2 via the root
# package.json script) and `lychee` (single binary, see .lychee.toml). These
# cover docs/** plus root-level guides. The file set for Markdown linting lives
# in package.json's `lint:md` script (single source of truth), invoked here.
LYCHEE ?= lychee

lint-md:
	npm run lint:md

lint-links:
	$(LYCHEE) --config .lychee.toml README.md docs CONTRIBUTING.md GUARDRAILS.md REVIEW.md STYLEGUIDE.md

lint-docs: lint-md lint-links

# Python unit tests for the devenv mock LLM's scenario dispatch and tiered
# replies (devenv/mockllm/test_server.py). No third-party deps: stdlib unittest.
test-mockllm:
	python3 -m unittest discover -s devenv/mockllm -p 'test_server.py'

# Rejects a Co-Authored-By trailer on any commit this branch adds over
# origin/main. Commits already on main are exempt. Override: BASE=origin/other.
BASE ?= origin/main

check-commits:
	$(GO_ENV) $(GO) run ./tools/checkcommits --base $(BASE)

# Opt-in, per clone: git hooks are not versioned, so each clone installs its own.
# Refuses to overwrite an existing pre-push hook; pass FORCE=1 to replace it
# explicitly, or combine manually by adding `make check-commits` to your hook.
hooks-install:
	@hook="$$(git rev-parse --git-path hooks)/pre-push"; \
	mkdir -p "$$(dirname "$$hook")"; \
	if [ -e "$$hook" ] && [ "$(FORCE)" != "1" ]; then \
		echo "refusing to overwrite existing $$hook (pass FORCE=1 to replace, or add 'make check-commits' to it manually)" >&2; \
		exit 1; \
	fi; \
	printf '#!/bin/sh\nexec make check-commits\n' > "$$hook"; \
	chmod +x "$$hook"; \
	echo "installed $$hook"

# check is the required merge gate: loc + minfunc + lint + test + lint-docs
# (Markdown and link checks) + the mock LLM scenario tests + commit trailers.
# Run before pushing.
check: loc minfunc lint test test-mockllm lint-docs check-commits
