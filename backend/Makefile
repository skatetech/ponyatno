.DEFAULT_GOAL := help
GOBIN := $(shell go env GOPATH)/bin

.PHONY: help dev worker build test test-integration cover lint fmt fmt-check gen migrate seed

help: ## Show targets
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-18s %s\n", $$1, $$2}'

.env:
	cp .env.example .env

dev: .env ## Run the API with hot reload (needs `make infra` in the repo root)
	@test -x $(GOBIN)/air || go install github.com/air-verse/air@latest
	go build -o ./tmp/mcp-demo ./cmd/mcp-demo
	PATH="$(CURDIR)/tmp:$$PATH" $(GOBIN)/air

worker: .env ## Run the queue worker
	go build -o ./tmp/mcp-demo ./cmd/mcp-demo
	PATH="$(CURDIR)/tmp:$$PATH" go run ./cmd/worker

build: ## Build all binaries into ./tmp
	go build -o ./tmp/ ./cmd/...

test: ## Unit and handler tests (no Docker needed)
	go test ./... -race -count=1

# Colima exposes its socket outside /var/run; testcontainers needs to know both paths.
COLIMA_SOCK := $(HOME)/.colima/default/docker.sock
test-integration: ## Integration tests with testcontainers (needs Docker)
	$(if $(wildcard $(COLIMA_SOCK)),DOCKER_HOST=unix://$(COLIMA_SOCK) TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock TESTCONTAINERS_RYUK_DISABLED=true) \
	go test ./internal/integration/... -tags=integration -race -count=1 -timeout 10m

cover: ## Coverage report for services
	go test ./internal/... -coverprofile=coverage.out -count=1
	go tool cover -func=coverage.out | tail -1

lint: ## golangci-lint
	golangci-lint run ./...

fmt: ## Format code
	gofmt -w cmd internal db

fmt-check: ## Fail when code is not formatted
	@test -z "$$(gofmt -l cmd internal db)" || (echo "run make fmt:"; gofmt -l cmd internal db; exit 1)

gen: ## Regenerate sqlc code
	sqlc generate

migrate: .env ## Apply migrations and sync permissions
	go run ./cmd/seed -migrate-only

seed: .env ## Apply migrations and create dev users
	go run ./cmd/seed
