# Makefile — local mirror of CI (ADR 0007, docs/GUIDELINES.md).
# `make check` is the gate for every change: fmt-check + vet + lint + test + build.

GO ?= go

# The templ CLI via the go.mod `tool` directive — version-pinned to the
# module graph, no separate install needed (`go tool templ generate`).
TEMPL := $(GO) tool templ

.PHONY: fmt fmt-check generate vet lint test build check test-integration security

# generate turns .templ sources into _templ.go Go files (committed, so a
# plain `go build` works without this step; CI mirrors make check).
generate:
	$(TEMPL) generate

fmt:
	$(GO) fmt ./...

fmt-check:
	@out=$$(gofmt -l .); \
	if [ -n "$$out" ]; then \
		echo "gofmt needed on:"; echo "$$out"; exit 1; \
	fi

vet:
	$(GO) vet ./...

lint:
	golangci-lint run ./...

test:
	$(GO) test ./...

build:
	$(GO) build ./...

# generate first: vet/lint/test/build compile the generated _templ.go files,
# and fmt-check must see them gofmt-clean.
check: generate fmt-check vet lint test build

test-integration:
	@echo "integration tests: go test -tags=integration (DATABASE_URL, default: local compose Postgres)"
	@$(GO) test -tags=integration -count=1 -v ./...

# security mirrors CI's security job (issue 52): known-vulnerability scan
# + security lint. Not part of `check` (it needs network and is slower);
# the tools are installed like golangci-lint (ADR 0007):
#   go install golang.org/x/vuln/cmd/govulncheck@v1.11.0
#   go install github.com/securego/gosec/v2/cmd/gosec@v2.31.0
security:
	govulncheck ./...
	gosec ./...
