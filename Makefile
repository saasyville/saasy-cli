VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X main.version=$(VERSION)
PKGS    := ./cmd/... ./internal/...
MODULE_TYPES := ^github[.]com/saasyville/saasy-cli/

# bash for pipefail: a painted target's exit status must be the tool's, not
# the painter's.
SHELL := /bin/bash

# test-run: selected tests, verbose, integration tag on.
#   make test-run RUN=TestCollectRefusals PKG=./internal/vcs/
RUN ?= .
PKG ?= $(PKGS)

# PAINT defines paint(), a filter that colors go's output the way saasy
# colors its own (internal/cli): green for healthy, red for failures, yellow
# for skips and warnings, dim for labels, and cyan for a test's "expected to
# fail (why):" note, so the git error under it is not read as the test
# failing. It colors only when stdout is a
# terminal and NO_COLOR is unset, so the gate, CI, and a pipe get the plain
# text. COLOR=always forces it.
define PAINT
set -o pipefail; e=$$(printf '\033'); \
paint() { \
	if [ "$(COLOR)" = always ] || { [ -t 1 ] && [ -z "$$NO_COLOR" ] && [ "$$TERM" != dumb ]; }; then \
		sed -E \
			-e "s/^( *--- PASS.*|PASS|ok[[:space:]].*)$$/$${e}[32m\1$${e}[0m/" \
			-e "s/^( *--- FAIL.*|FAIL.*|panic:.*|[^[:space:]]+\.go:[0-9]+:.*|gofmt:.*)$$/$${e}[31m\1$${e}[0m/" \
			-e "s/^( *--- SKIP.*)$$/$${e}[33m\1$${e}[0m/" \
			-e "s/^( *=== .*|\?[[:space:]].*|# .*)$$/$${e}[2m\1$${e}[0m/" \
			-e "s/(expected to fail[^:]*:)/$${e}[36m\1$${e}[0m/"; \
	else cat; fi; \
}
endef

.PHONY: build install test test-integration test-run lint vet-linux fmt clean

build:
	go build -ldflags "$(LDFLAGS)" -o bin/saasy ./cmd/saasy

install:
	go install -ldflags "$(LDFLAGS)" ./cmd/saasy

test:
	@echo "go test $(PKGS)"
	@$(PAINT); go test $(PKGS) 2>&1 | paint

# The limit is for the real-CLI tests (SAASY_RUNNER_TEST=1), which start a
# session each: a test binary that go stops at its default ten minutes runs
# no cleanup, and would leave a session and its folders behind.
test-integration:
	@echo "go test -tags integration -timeout 45m $(PKGS)"
	@$(PAINT); go test -tags integration -timeout 45m $(PKGS) 2>&1 | paint

test-run:
	@$(PAINT); go test -tags integration -count=1 -v -timeout 45m -run '$(RUN)' $(PKG) 2>&1 | paint

# Vet for Linux and the host, check formatting and check switches over
# this module's types. The analyzer's -tags flag has no effect, so pass
# integration to the Go command it uses to load packages.
lint: vet-linux
	@echo "go vet $(PKGS)"
	@$(PAINT); go vet $(PKGS) 2>&1 | paint
	@$(PAINT); unformatted="$$(gofmt -l cmd internal)"; \
	if [ -n "$$unformatted" ]; then \
		{ echo "gofmt: these files need formatting (run make fmt):"; echo "$$unformatted"; } | paint; exit 1; \
	fi
	@echo "go tool exhaustive -typeonly '$(MODULE_TYPES)' $(PKGS) (integration)"
	@$(PAINT); GOFLAGS="$(GOFLAGS) -tags=integration" go tool exhaustive -typeonly '$(MODULE_TYPES)' $(PKGS) 2>&1 | paint

# vet-linux builds the Linux half of the files kept by platform (the broker's
# peer check, the terminals, the policy's sweep) on any machine: the gate
# vets only the one it runs on.
vet-linux:
	@echo "GOOS=linux go vet $(PKGS)"
	@$(PAINT); GOOS=linux go vet $(PKGS) 2>&1 | paint

fmt:
	gofmt -w cmd internal

clean:
	rm -rf bin
