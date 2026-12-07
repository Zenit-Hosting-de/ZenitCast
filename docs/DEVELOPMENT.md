# Development

## Prerequisites

- Go (version from `go.mod`)
- Node.js 24 and npm (frontend in `web/`)
- Docker with Compose (for local PostgreSQL and Redis), or your own PostgreSQL 15+ and Redis 7+
- `make` (optional; every target is a short command you can also run by hand, see `make help`)

No LLM CLI and no LLM API key is needed for development: adapter tests use the fake CLI in `tools/fakecli`.

## Repository layout

| Path | Content |
|---|---|
| `cmd/zenitcast` | main binary: roles `app`, `worker`, `all`; subcommands `migrate`, `healthcheck`, `admin`, `version` |
| `internal/` | backend packages (see [ARCHITECTURE.md](ARCHITECTURE.md), section 3) |
| `internal/web/dist` | frontend build output, embedded into the binary |
| `web/` | Angular frontend with zenit-ui |
| `defaults/` | embedded default configuration, schemas, presets, prompts, examples |
| `deploy/` | Docker Compose and Kubernetes manifests |

## Local PostgreSQL and Redis

With Docker, `make deps-up` starts two throwaway containers bound to `127.0.0.1`:

```sh
make deps-up      # postgres:17-alpine on 5432 (trust auth, database zenitcast_test), redis:7-alpine on 6379
make deps-down    # removes both containers (and their data)
```

Any existing PostgreSQL and Redis work as well. Create a database for tests (`createdb zenitcast_test`) and one for
running the app (`createdb zenitcast`).

## Running tests

```sh
make test                 # go test -race ./... ; integration tests are skipped
make test-integration     # with the services below
```

Integration tests read two environment variables and call `t.Skip` when they are unset:

| Variable | Example |
|---|---|
| `ZENITCAST_TEST_DATABASE_URL` | `postgres://postgres@127.0.0.1:5432/zenitcast_test?sslmode=disable` |
| `ZENITCAST_TEST_REDIS_URL` | `redis://127.0.0.1:6379` |

```sh
export ZENITCAST_TEST_DATABASE_URL='postgres://postgres@127.0.0.1:5432/zenitcast_test?sslmode=disable'
export ZENITCAST_TEST_REDIS_URL='redis://127.0.0.1:6379'
go test -race -count=1 ./...
go test -run TestScheduler ./internal/schedule/   # a single package or test
```

Rules for tests:

- **PostgreSQL:** use `internal/store/storetest`. `storetest.New(t)` creates a fresh, migrated schema with a random
  name and drops it in `t.Cleanup`, so tests and packages can run in parallel against the same database.
- **Redis:** use a unique key prefix per test (for example `"test:" + t.Name() + ":" + random`) and delete the keys
  in `t.Cleanup`. Pure unit tests can use `miniredis` instead of a real Redis.
- **LLM adapters:** run the real `CLIAdapter` against `tools/fakecli`, never against real CLIs.
- **Connectors:** test against `net/http/httptest` servers, never against real platforms.
- **Time:** inject a clock; do not call `time.Now()` directly in scheduling logic.

- **Migrations:** every file in `internal/store/migrations` needs a working `-- +goose Down` section, because
  `TestMigrateUpDownUp` runs all of them down and up again. Down migrations are for tests only; production rollback
  means restoring the backup taken before the update (see DEPLOYMENT.md, "Updates and rollback").

Linting:

```sh
make fmt vet lint         # gofmt, go vet, staticcheck
```

Frontend tests:

```sh
cd web
npm ci
npm test -- --watch=false
```

## Running the app locally

All roles in one process (`ZENITCAST_ROLE=all` is the default):

```sh
export ZENITCAST_DATABASE_URL='postgres://postgres@127.0.0.1:5432/zenitcast?sslmode=disable'
export ZENITCAST_REDIS_URL='redis://127.0.0.1:6379/0'
export ZENITCAST_REDIS_PREFIX='zc-dev:'
export ZENITCAST_ENCRYPTION_KEY="$(openssl rand -base64 32)"   # keep it stable if you want to keep secrets
export ZENITCAST_PUBLIC_URL='http://localhost:4200'
export ZENITCAST_SETUP_KEY='dev-setup-key'
export ZENITCAST_DATA_DIR="$PWD/tmp/data"
export ZENITCAST_LOG_FORMAT=text ZENITCAST_LOG_LEVEL=debug
make run                  # go run ./cmd/zenitcast
```

The API listens on `:8080`. Without a frontend build the embedded UI is empty; use the dev server below, or run
`make build-all` to build the frontend into `internal/web/dist` and embed it.

## Frontend dev server

```sh
cd web
npm ci
npm start                 # ng serve on http://localhost:4200
```

The dev server proxies `/api` to `http://localhost:8080` via `web/proxy.conf.json` (including the WebSocket
endpoints under `/api/ws`, with `"ws": true`). `/healthz`, `/readyz` and `/metrics` are not proxied: query them on
`:8080` directly. Session cookies work because the browser only talks to `localhost:4200`. Set `ZENITCAST_PUBLIC_URL=http://localhost:4200` so OAuth
callbacks and links point at the dev server.

A production build (`npm run build`) writes to `internal/web/dist`, which the Go binary embeds.

## Building the image

```sh
make docker               # docker build with VERSION/COMMIT build args
docker run --rm ghcr.io/zenit-hosting-de/zenitcast:$(git describe --tags --always) version
```

The Dockerfile builds the frontend in a Node stage, the binary in a Go stage (`CGO_ENABLED=0`, `-trimpath`, version
via `-ldflags "-X main.version=... -X main.commit=..."`) and copies it into a Debian slim runtime with
`ca-certificates`, `tini`, `curl`, `git`, `bash` and Node.js. It never contains LLM CLIs.

## Dependencies

- Add Go modules with `go get module@version`; only permissive licenses (MIT, BSD, ISC, Apache-2.0).
- CI checks licenses with `go-licenses` and `license-checker-rseidelsohn`.
- Dependabot opens weekly update PRs for Go, npm, GitHub Actions and the Docker base images.

## Releases

1. Move the entries under **Unreleased** in `CHANGELOG.md` to a new `## [X.Y.Z] - YYYY-MM-DD` section.
2. Tag and push: `git tag vX.Y.Z && git push origin vX.Y.Z`.
3. `release.yml` builds and pushes the multi-arch image by digest, signs it with cosign (keyless), generates and
   attests one SBOM per platform, then tags it (`vX.Y.Z`, `X.Y`, `latest`), builds binaries and creates the GitHub
   release with the changelog section as notes. Only `vMAJOR.MINOR.PATCH[-PRERELEASE]` tags are released.
