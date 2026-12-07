# ZenitCast developer tasks. Run "make help" for an overview.

SHELL := /bin/bash

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
IMAGE   ?= ghcr.io/zenit-hosting-de/zenitcast
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT)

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
build-all: web-build build ## Build the frontend, then the binary with it embedded

.PHONY: run
run: ## Run the role from ZENITCAST_ROLE (default all); needs ZENITCAST_* env vars
	go run ./cmd/zenitcast

.PHONY: fmt
fmt: ## Format Go code
	gofmt -w $$(git ls-files '*.go')

.PHONY: fmt-check
fmt-check: ## Fail if Go code is not gofmt-formatted
	@out=$$(gofmt -l $$(git ls-files '*.go')); if [ -n "$$out" ]; then echo "$$out"; exit 1; fi

.PHONY: vet
vet: ## Run go vet
	go vet ./...

.PHONY: lint
lint: vet ## Run go vet and staticcheck
	go run honnef.co/go/tools/cmd/staticcheck@latest ./...

.PHONY: test
test: ## Run unit tests (integration tests skip without services)
	go test -race ./...

.PHONY: test-integration
test-integration: ## Run all tests against local Postgres and Redis
	ZENITCAST_TEST_DATABASE_URL='$(TEST_DATABASE_URL)' ZENITCAST_TEST_REDIS_URL='$(TEST_REDIS_URL)' go test -race -count=1 ./...

.PHONY: cover
cover: ## Run all tests with a coverage summary
	ZENITCAST_TEST_DATABASE_URL='$(TEST_DATABASE_URL)' ZENITCAST_TEST_REDIS_URL='$(TEST_REDIS_URL)' go test -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -n 1

.PHONY: web-install
web-install: ## Install frontend dependencies
	cd web && npm ci

.PHONY: web-build
web-build: ## Build the frontend into internal/web/dist
	cd web && npm run build

.PHONY: web-test
web-test: ## Run frontend tests
	cd web && npm test -- --watch=false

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
docker: ## Build the container image
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) -t $(IMAGE):$(VERSION) .

.PHONY: validate-json
validate-json: ## Check that all JSON files outside web/ parse
	@for f in $$(git ls-files '*.json' | grep -v '^web/'); do python3 -m json.tool "$$f" >/dev/null || { echo "invalid: $$f"; exit 1; }; done; echo "all JSON files parse"

.PHONY: clean
clean: ## Remove local build output
	rm -f bin/zenitcast coverage.out
