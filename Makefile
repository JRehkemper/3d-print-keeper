# Makefile — local mirror of CI (ADR 0007, docs/GUIDELINES.md).
# `make check` is the gate for every change: fmt-check + vet + lint + test + build.

GO ?= go

.PHONY: fmt fmt-check vet lint test build check test-integration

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

check: fmt-check vet lint test build

test-integration:
	@echo "integration tests: go test -tags=integration (DATABASE_URL, default: local compose Postgres)"
	@$(GO) test -tags=integration -count=1 -v ./...
