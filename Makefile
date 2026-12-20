# ZenitCast developer tasks. Run "make help" for an overview.

SHELL := /bin/bash

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
IMAGE   ?= ghcr.io/zenit-hosting-de/zenitcast
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT)

# Tool versions, kept in step with .github/workflows/pipeline.yml.
STATICCHECK_VERSION ?= 2026.2.2
GOVULNCHECK_VERSION ?= v1.10.0
ACTIONLINT_VERSION  ?= v1.7.12
HADOLINT_VERSION    ?= v2.16.1

# Local integration test services (see docs/DEVELOPMENT.md).
TEST_DATABASE_URL ?= postgres://postgres@127.0.0.1:5432/zenitcast_test?sslmode=disable
TEST_REDIS_URL    ?= redis://127.0.0.1:6379

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help
	@grep -hE '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2}'

.PHONY: build
build: ## Build the Go binary to bin/zenitcast (embeds whatever is in internal/web/dist)
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/zenitcast ./cmd/zenitcast

.PHONY: build-all
build-all: web build ## Build the frontend, then the binary with it embedded

.PHONY: run
run: ## Run the role from ZENITCAST_ROLE (default all); needs ZENITCAST_* env vars
	go run ./cmd/zenitcast

.PHONY: fmt
fmt: ## Format Go code
	git ls-files -z '*.go' | xargs -0 gofmt -w

.PHONY: fmt-check
fmt-check: ## Fail if Go code is not gofmt-formatted
	@out=$$(git ls-files -z '*.go' | xargs -0 gofmt -l); if [ -n "$$out" ]; then echo "$$out"; exit 1; fi

.PHONY: vet
vet: ## Run go vet
	go vet ./...

.PHONY: lint
lint: fmt-check vet ## Check formatting, run go vet and staticcheck
	go run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) ./...

.PHONY: lint-web
lint-web: web/node_modules ## Run ESLint and Stylelint on the frontend
	cd web && npm run lint

.PHONY: lint-ci
lint-ci: ## Lint GitHub workflows (actionlint) and the Dockerfile (hadolint, local binary or container)
	go run github.com/rhysd/actionlint/cmd/actionlint@$(ACTIONLINT_VERSION)
	@if command -v hadolint >/dev/null; then hadolint Dockerfile; \
	 else docker run --rm -i hadolint/hadolint:$(HADOLINT_VERSION) < Dockerfile; fi

.PHONY: vuln
vuln: ## Report known vulnerabilities in reachable Go code (govulncheck)
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

.PHONY: test
test: ## Run unit tests (integration tests skip without services)
	go test -race ./...

.PHONY: test-install
test-install: ## Run the scenario tests of deploy/install.sh (stub kubectl and helm, no cluster)
	bash deploy/test/install_test.sh

.PHONY: test-compose-setup
test-compose-setup: ## Run the scenario tests of deploy/compose/setup.sh (stub docker, openssl and curl)
	bash deploy/test/compose_setup_test.sh

.PHONY: compose-install
compose-install: ## Set up or update ZenitCast with Docker Compose in deploy/compose (guided; ARGS="--domain HOST --yes")
	deploy/compose/setup.sh $(ARGS)

.PHONY: test-integration
test-integration: ## Run all tests against local Postgres and Redis
	ZENITCAST_TEST_DATABASE_URL='$(TEST_DATABASE_URL)' ZENITCAST_TEST_REDIS_URL='$(TEST_REDIS_URL)' go test -race -count=1 ./...

.PHONY: cover
cover: ## Run all tests with a coverage summary
	ZENITCAST_TEST_DATABASE_URL='$(TEST_DATABASE_URL)' ZENITCAST_TEST_REDIS_URL='$(TEST_REDIS_URL)' go test -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -n 1

.PHONY: web-install
web-install: ## Install frontend dependencies (clean install from package-lock.json)
	cd web && npm ci

web/node_modules: web/package-lock.json
	cd web && npm ci
	@touch $@

.PHONY: web
web: web/node_modules ## Build the frontend into internal/web/dist (installs dependencies if needed)
	cd web && npm run build

.PHONY: web-build
web-build: web ## Alias for "web"

.PHONY: web-test
web-test: web/node_modules ## Run frontend unit tests
	cd web && npm test

.PHONY: e2e
e2e: web/node_modules ## Run Playwright end-to-end tests against the mock API (E2E_CHROMIUM=/path/to/chrome to use a local browser)
	cd web && npm run e2e

.PHONY: web-dev
web-dev: ## Start the Angular dev server (proxies /api to :8080)
	cd web && npm start

.PHONY: deps-up
deps-up: ## Start throwaway Postgres (5432) and Redis (6379) containers for development and tests
	docker run -d --name zc-dev-postgres -p 127.0.0.1:5432:5432 \
	  -e POSTGRES_HOST_AUTH_METHOD=trust -e POSTGRES_DB=zenitcast_test postgres:17-alpine
	docker run -d --name zc-dev-redis -p 127.0.0.1:6379:6379 redis:7-alpine

.PHONY: deps-down
deps-down: ## Stop and remove the development Postgres and Redis containers
	docker rm -f zc-dev-postgres zc-dev-redis

.PHONY: docker
docker: ## Build the container image for the local platform (tag: IMAGE:VERSION)
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) -t $(IMAGE):$(VERSION) .

.PHONY: install
install: ## Install or upgrade ZenitCast in the current Kubernetes cluster (options: ARGS="--domain cast.example.org")
	./deploy/install.sh $(ARGS)

.PHONY: validate-json
validate-json: ## Check that all JSON files outside web/ parse
	@git ls-files -z '*.json' | while IFS= read -r -d '' f; do case "$$f" in web/*) continue ;; esac; python3 -m json.tool "$$f" >/dev/null || { echo "invalid: $$f"; exit 1; }; done && echo "all JSON files parse"

.PHONY: clean
clean: ## Remove local build output
	rm -rf bin/ coverage.out
	if [ -d internal/web/dist ]; then find internal/web/dist -mindepth 1 ! -name .gitkeep -delete; fi
