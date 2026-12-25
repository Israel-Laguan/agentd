# Test image - Run agentd tests as a non-root user inside a container
#
# Build:  podman build -f test/container/Dockerfile -t agentd-test .
# Run:    podman run --rm agentd-test
# Run all tests non-root so permission-sensitive tests behave correctly.

FROM golang:1.26.12-alpine AS tester
WORKDIR /src

# Install sqlite libs so modernc.org/sqlite tests can run, and bash which the
# sandbox BashExecutor tests invoke (the runtime image also ships bash).
RUN apk add --no-cache sqlite-libs bash

ENV GOCACHE=/tmp/.gocache \
    GOMODCACHE=/tmp/.gomodcache \
    GOTOOLCHAIN=local

COPY go.mod go.sum ./
RUN mkdir -p /tmp/.gocache /tmp/.gomodcache && go mod download

COPY . .

# Create a non-root user matching the project's runtime user conventions.
RUN adduser -D -s /bin/bash tester \
    && chown -R tester:tester /src /tmp/.gocache /tmp/.gomodcache
USER tester

# Run the same test command the project uses, sans -race (musl + race detector
# requires additional setup; permission tests are the priority here).
CMD ["go", "test", "-v", "-cover", "./..."]
