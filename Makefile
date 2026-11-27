.DEFAULT_GOAL := help
COMPOSE := docker compose
ALL := --profile backend --profile frontend
API_URL ?= http://localhost:8080

.PHONY: help dev up down infra backend worker frontend test test-integration lint fmt migrate seed gen smoke load logs clean

help: ## Show targets
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-18s %s\n", $$1, $$2}'

.env:
	cp .env.example .env

dev: .env ## Start everything in Docker (frontend :5173, API :8080)
	$(COMPOSE) $(ALL) up --build

up: .env ## Same as dev, detached
	$(COMPOSE) $(ALL) up --build -d --wait

down: ## Stop everything
	$(COMPOSE) $(ALL) --profile infra down

infra: .env ## Start only Postgres and Redis
	$(COMPOSE) --profile infra up -d --wait

backend: ## Run the API on the host with hot reload (needs `make infra`)
	$(MAKE) -C backend dev

worker: ## Run the queue worker on the host
	$(MAKE) -C backend worker

frontend: ## Run the Vite dev server (API address from VITE_API_URL)
	cd frontend && npm install && npm run dev

test: ## Backend unit tests + frontend tests
	$(MAKE) -C backend test
	cd frontend && npm test

test-integration: ## Backend integration tests (needs Docker)
	$(MAKE) -C backend test-integration

lint: ## Lint backend and frontend
	$(MAKE) -C backend fmt-check lint
	cd frontend && npm run lint && npm run typecheck

fmt: ## Format backend and frontend
	$(MAKE) -C backend fmt
	cd frontend && npm run format

migrate: ## Apply migrations (host; needs `make infra`)
	$(MAKE) -C backend migrate

seed: ## Apply migrations and create dev users
	$(MAKE) -C backend seed

gen: ## Regenerate sqlc code and frontend API types from docs/openapi.yaml
	$(MAKE) -C backend gen
	cd frontend && npm run gen:api

smoke: ## End-to-end smoke test against a running stack
	API_URL=$(API_URL) ./scripts/smoke.sh

load: ## k6 load scenarios against a running stack (see deploy/k6/RESULTS.md)
	API_URL=$(API_URL) SCENARIOS="$(SCENARIOS)" ./deploy/k6/run.sh

logs: ## Tail logs
	$(COMPOSE) $(ALL) logs -f --tail=100

clean: ## Stop everything and delete volumes
	$(COMPOSE) $(ALL) --profile infra down -v
